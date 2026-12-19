package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"swarm/internal/plan"
)

type slot struct {
	run, node, kind string
	write           bool
	cancel          context.CancelFunc
}
type Engine struct {
	questions   questionService
	coordinator coordinatorBoot // fixed before serving any request

	mu         sync.Mutex
	store      *Store
	c          Config
	live       map[string]slot
	unrecorded map[string]bool
	probes     map[string]*pendingProbe
	admission  chan struct{}
	wg         sync.WaitGroup
	wake       chan struct{}
	stop       bool
	shareSlots bool   // under mu, give competing goals one admission per sweep
	lastServed string // resume the next sweep after the last successful admission
}

func engine(c Config) (*Engine, error) {
	s, e := openStore()
	if e != nil {
		return nil, e
	}
	en := &Engine{store: s, probes: make(map[string]*pendingProbe), admission: make(chan struct{}, min(c.Parallel, 8)), c: c, live: map[string]slot{}, unrecorded: map[string]bool{}, wake: make(chan struct{}, 1)}
	if err := en.recoverQuestions(); err != nil {
		s.close()
		return nil, err
	}
	ids, e := s.ids(false)
	if e != nil {
		s.close()
		return nil, e
	}
	for _, id := range ids {
		r, e := s.get(id)
		if e != nil {
			s.close()
			return nil, e
		}
		if !r.working() {
			continue
		}
		if e = en.repair(r); e != nil {
			s.close()
			return nil, e
		}
	}
	return en, nil
}
func (en *Engine) notify() {
	select {
	case en.wake <- struct{}{}:
	default:
	}
}
func (en *Engine) loop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			en.mu.Lock()
			en.stop = true
			en.questions.stop()
			for _, s := range en.live {
				s.cancel()
			}
			en.mu.Unlock()
			en.wg.Wait()
			return
		case <-en.wake:
		case <-tick.C:
		}
		en.mu.Lock()
		en.repairUnrecorded()
		ids, e := en.store.ids(true)
		if e == nil {
			en.shareSlots = len(ids) > 1
			if en.shareSlots {
				ids = en.fairOrder(ids)
			}
			for _, id := range ids {
				if en.unrecorded[id] {
					continue
				}
				r, err := en.store.get(id)
				if err == nil {
					err = en.step(r)
				}
				if err != nil {
					log.Printf("scheduler %s: %v", id, err)
				}
			}
		} else {
			log.Print(e)
		}
		en.mu.Unlock()
	}
}
func (en *Engine) state(r *Run, state, reason string) error {
	r.State = state
	r.Reason = reason
	return en.store.record(r, "state", map[string]string{"state": state, "reason": reason})
}
func (en *Engine) step(r *Run) error {
	if r.State == "cancelling" {
		if !r.working() {
			if r.hasUnknown() {
				return en.state(r, "blocked", "cancellation pending receipt reconciliation")
			}
			return en.state(r, "cancelled", "")
		}
		return nil
	}
	if r.State == "pausing" {
		if !r.working() {
			return en.state(r, "paused", "")
		}
		return nil
	}
	if !r.checksMatch(en.c) {
		return en.state(r, "blocked", "check manifest changed")
	}
	if r.expireDecisions() {
		if err := en.store.record(r, "decision.expired", r.Goal.Decisions); err != nil {
			return err
		}
	}
	if time.Now().Unix() >= r.Deadline {
		return en.state(r, "blocked", "run deadline reached")
	}
	if r.State == "revising" {
		if r.working() {
			return nil
		}
		r.Revision++
		r.Tasks = nil
		r.Phase = "plan"
		r.resetPlan()
		return en.state(r, "queued", "replan from pinned base; previous artifacts retained")
	}
	if r.State == "switching" {
		if r.working() {
			return nil
		}
		return en.launch(r, "handoff", Task{ID: "@handoff"}, "local")
	}
	unknown := false
	for _, a := range r.Attempts {
		if a.Status == "unknown" && r.canIsolateUnknown(a) {
			unknown = true
			continue
		}
		if a.Status == "unknown" || a.Revision == r.Revision && a.Status == "failed" {
			return en.state(r, "blocked", a.Task+": "+a.Error)
		}
	}
	if r.Phase == "execute" {
		if r.gated("@plan") {
			return en.waitForDecision(r)
		}
		complete := true
		eligible := false
		for _, t := range r.Tasks {
			if x := r.latest(t.ID); x != nil {
				if x.Status != "done" {
					complete = false
				}
				continue
			}
			complete = false
			ready := true
			for _, k := range t.Depends {
				if a := r.latest(k); a == nil || a.Status != "done" {
					ready = false
				}
			}
			for _, other := range r.Tasks {
				if x := r.latest(other.ID); x != nil && one(x.Status, "running", "unknown") && plan.Overlap(t.Write, other.Write) && (t.Candidate == "" || t.Candidate != other.Candidate) {
					ready = false
				}
			}
			if ready {
				hold, err := en.milestone(r, t.ID)
				if err != nil {
					return en.state(r, "blocked", err.Error())
				}
				if hold {
					continue
				}
				eligible = true
				node, e := en.node(r, t)
				if e != nil {
					return en.state(r, "blocked", e.Error())
				}
				before := len(en.live)
				if e = en.launch(r, "worker", t, node); e != nil || r.State == "blocked" {
					return e
				}
				if en.shareSlots && len(en.live) > before {
					en.notify()
					return nil
				}
			}
		}
		if !complete {
			if r.Goal != nil && !eligible && !r.working() {
				if unknown {
					return en.state(r, "blocked", "unresolved worker outcome")
				}
				return en.waitForDecision(r)
			}
			return nil
		}
		for _, t := range r.Tasks {
			if t.Candidate != "" && r.Selections[t.Candidate] == "" {
				if r.working() {
					return nil
				}
				if r.Request.Commander == "manual" {
					return en.state(r, "choosing", "select candidate")
				}
				return en.launch(r, "selection", Task{ID: "@selection"}, "local")
			}
		}
		if r.Goal != nil && r.Goal.Endpoint == "report" {
			return en.finishReport(r)
		}
		hold, err := en.milestone(r, "@integration")
		if err != nil {
			return en.state(r, "blocked", err.Error())
		}
		if hold {
			return en.waitForDecision(r)
		}
		r.Phase = "integration"
	}
	if r.working() {
		return nil
	}
	if r.Phase == "review" && r.Request.Commander == "manual" {
		return en.state(r, "awaiting_review", "inspect Git worktree before approval")
	}
	return en.launch(r, r.Phase, Task{ID: "@" + r.Phase}, "local")
}
func (en *Engine) node(r *Run, t Task) (string, error) {
	if len(t.Depends) > 0 {
		ps, err := patches(r, t, false)
		if err != nil {
			return "", err
		}
		if len(ps) > 0 && (r.Request.Mode == "remote" || !one(t.Node, "local", "", "auto")) {
			return "", errors.New("remote dependency needs published baseline")
		}
		if len(ps) > 0 {
			return "local", nil
		}
	}
	if !one(t.Node, "", "auto") {
		return t.Node, nil
	}
	if r.Request.Mode == "local" {
		return "local", nil
	}
	var hosts []string
	for name, n := range en.c.Nodes {
		if one(r.Request.Project, n.Projects...) && (len(t.Write) == 0 || safeID.MatchString(n.Fetch[r.Request.Project])) {
			hosts = append(hosts, name)
		}
	}
	slices.Sort(hosts)
	if len(hosts) == 0 {
		if r.Request.Mode == "remote" {
			return "", errors.New("no node registered for project")
		}
		return "local", nil
	}
	load := map[string]int{}
	for _, v := range en.live {
		load[v.node]++
	}
	if (r.Request.Mode == "auto" || r.Request.Mode == "hybrid") && load["local"] == 0 {
		return "local", nil
	}
	slices.SortStableFunc(hosts, func(a, b string) int { return load[a] - load[b] })
	for _, host := range hosts {
		if load[host] < en.c.Nodes[host].Slots {
			return host, nil
		}
	}
	if r.Request.Mode == "remote" {
		// launch will defer until a remote slot opens.
		return hosts[0], nil
	}
	return "local", nil
}
func (en *Engine) launch(r *Run, kind string, t Task, node string) error {
	if len(en.live) >= en.c.Parallel {
		return nil
	}
	w, n, i := 0, 0, 0
	for _, v := range en.live {
		if v.write {
			w++
		}
		if v.node == node {
			n++
		}
		if v.kind == "integration" {
			i++
		}
	}
	if len(t.Write) > 0 && w >= en.c.WriteSlots || node != "local" && n >= en.c.Nodes[node].Slots || kind == "integration" && i >= en.c.IntegrationSlots {
		return nil
	}
	config := en.c
	if g := r.Goal; g != nil {
		if g.AttemptsUsed >= g.Budget.MaxAttempts {
			return en.state(r, "blocked", "goal attempt budget exhausted")
		}
		config.MaxRequests = min(config.MaxRequests, g.Budget.MaxRequests-g.PriorRequests)
		if kind != "integration" && (kind != "worker" || one(t.Action, "", "jcode")) {
			if g.Budget.MaxUSD != nil {
				return en.state(r, "blocked", "cannot guarantee monetary cap without an upstream reservation")
			}
			if countRequests(r.ID) > config.MaxRequests-2 {
				return en.state(r, "blocked", "goal request budget exhausted")
			}
		}
	}
	if r.Goal == nil && len(r.Attempts) >= en.c.MaxAttempts {
		return en.state(r, "blocked", "attempt budget exhausted")
	}
	if err := diskAdmission(en.c); err != nil {
		return en.state(r, "blocked", admissionPrefix+err.Error())
	}
	a := &Attempt{ID: uid(), Task: t.ID, Kind: kind, Node: node, Epoch: r.Epoch, Revision: r.Revision, Status: "running", Started: now()}
	if e := os.MkdirAll(attemptDir(r, a), 0700); e != nil {
		return e
	}
	r.Attempts = append(r.Attempts, a)
	if r.Goal != nil {
		r.Goal.AttemptsUsed++
	}
	if kind != "handoff" {
		r.State = "running"
	}
	if e := en.store.record(r, "attempt.started", a); e != nil {
		return e
	}
	var snap Run
	if e := json.Unmarshal(jsonBytes(r), &snap); e != nil {
		return e
	}
	if feedback := snap.repairFeedback(kind, t.ID); feedback != "" {
		snap.Instructions = append(snap.Instructions, feedback)
	}
	if snap.Goal != nil && snap.Goal.Autonomy == "L0" {
		snap.Instructions = append(snap.Instructions, "Read-only analysis. Use only Jcode read tasks with empty write arrays and report evidence; no code changes.")
	}
	if snap.Goal != nil && kind == "review" && len(snap.Request.Policy.Criteria) > 1 {
		snap.Instructions = append(snap.Instructions, `If accepting, the reason string MUST encode a JSON array [{"check":"check-key","finding":"specific evidence"}, ...] in policy.criteria order, one row per criterion. Use keys from its criterion_checks. Keep reason within 3900 UTF-8 bytes.`)
	}
	ctx, cancel := context.WithDeadline(context.Background(), minTime(time.Now().Add(time.Duration(en.c.Timeout)*time.Second), time.Unix(r.Deadline, 0)))
	en.lastServed = r.ID
	en.live[a.ID] = slot{r.ID, node, kind, len(t.Write) > 0, cancel}
	en.wg.Add(1)
	go func(x Attempt) {
		defer en.wg.Done()
		defer cancel()
		ctx := context.WithValue(ctx, managedJob{}, true)
		e := supervise(ctx, cancel, &snap, &x, func() error {
			var e error
			switch kind {
			case "worker":
				x.Result, e = runWorker(ctx, config, &snap, t, &x)
			case "integration":
				x.Result, e = integrate(ctx, config, &snap, &x)
			default:
				x.Result, e = commander(ctx, config, &snap, &x)
			}
			if e == nil && x.Kind == "review" && x.Result.Passed {
				e = verifyDelivery(ctx, &snap)
			}
			return e
		})
		x.Ended = now()
		x.Status = "done"
		if e != nil {
			x.Status = "failed"
			x.Error = trim(e.Error(), 800)
			if errors.Is(e, uncertain) {
				x.Status = "unknown"
			}
		}
		if err := atomicFile(filepath.Join(attemptDir(&snap, &x), "receipt.json"), jsonBytes(x)); err != nil {
			x.Status = "unknown"
			x.Error = err.Error()
		}
		en.finish(snap.ID, &x)
	}(*a)
	return nil
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func (en *Engine) finish(id string, x *Attempt) {
	en.mu.Lock()
	defer en.mu.Unlock()
	defer en.notify()
	delete(en.live, x.ID)
	r, e := en.store.get(id)
	if e != nil {
		en.unrecorded[id] = true
		log.Print(e)
		return
	}
	for i, a := range r.Attempts {
		if a.ID == x.ID && a.Status == "running" {
			r.Attempts[i] = x
			applyReceipt(r, x)
			r.Requests = countRequests(id)
			if e = en.store.record(r, "attempt."+x.Status, x); e != nil {
				en.unrecorded[id] = true
				log.Print(e)
			}
			return
		}
	}
}
func applyReceipt(r *Run, x *Attempt) {
	if r.Goal != nil && x.Status != "done" {
		x.FailureClass = r.faultClass(x)
	}
	if x.Status == "unknown" {
		if r.canIsolateUnknown(x) {
			return
		}
		r.State = "blocked"
		r.Reason = "unknown outcome: " + x.ID
		return
	}
	if r.State == "cancelling" || r.CancelRequested {
		x.Status = "cancelled"
		return
	}
	if x.Revision != r.Revision || (r.Goal != nil || x.Kind != "worker") && x.Epoch != r.Epoch {
		x.Status = "superseded"
		return
	}
	if x.Status != "done" {
		if r.Goal != nil && one(r.State, "running", "pausing") && r.goalRetryable(x) {
			r.repairGoal(x)
			return
		}
		if x.Kind == "handoff" {
			r.Pending = ""
			r.State = "paused"
			r.Reason = x.Error
			x.Status = "superseded"
		} else if r.State != "revising" && r.State != "switching" {
			r.State = "blocked"
			r.Reason = x.Task + ": " + x.Error
		}
		return
	}
	switch x.Kind {
	case "plan":
		r.Tasks = x.Result.Plan
		if r.Goal != nil {
			if err := installGates(r); err != nil {
				r.stopGoal(err.Error())
				return
			}
			r.reuseIndependent()
		}
		r.Phase = "execute"
	case "selection":
		_ = json.Unmarshal([]byte(x.Result.Text), &r.Selections)
	case "integration":
		r.Delivery = x.Result.Path
		r.Phase = "review"
		if r.Goal != nil && r.Request.Commander == "manual" {
			if err := r.judgeGoal(); err != nil {
				r.stopGoal(err.Error())
			} else {
				r.Summary = x.Result.Text
			}
		}
	case "review":
		r.Summary = x.Result.Text
		if x.Result.Passed {
			if r.Goal != nil {
				if err := r.judgeGoal(); err != nil {
					r.stopGoal(err.Error())
				}
				return
			}
			r.Phase = "complete"
			r.State = "ready"
		} else {
			if r.Goal != nil {
				x.Error = "review rejected"
				x.FailureClass = "review_rejected"
				x.Status = "failed"
				r.repairGoal(x)
				return
			}
			r.State = "blocked"
			r.Reason = x.Result.Text
			x.Status = "failed"
			x.Error = "review rejected"
		}
	case "handoff":
		if x.Result.Passed {
			r.Request.Commander = r.Pending
			r.State = "queued"
			r.Reason = ""
		} else {
			r.State = "paused"
			r.Reason = x.Result.Text
		}
		r.Pending = ""
	}
}

var uncertain = fmt.Errorf("remote outcome unknown")

// SQLite orders by last update, so receipt traffic alone could otherwise
// postpone the same ready run forever. Favor idle runs and rotate ties on a
// stable ring; preserve submission order on the initial sweep.
func (en *Engine) fairOrder(ids []string) []string {
	if en.lastServed == "" {
		return ids
	}
	slices.Sort(ids)
	pos, _ := slices.BinarySearch(ids, en.lastServed)
	if pos < len(ids) && ids[pos] == en.lastServed {
		pos++
	}
	ids = append(slices.Clone(ids[pos:]), ids[:pos]...)
	load := map[string]int{}
	for _, s := range en.live {
		load[s.run]++
	}
	slices.SortStableFunc(ids, func(a, b string) int { return load[a] - load[b] })
	return ids
}

func (r *Run) hasUnknown() bool {
	return slices.ContainsFunc(r.Attempts, func(a *Attempt) bool { return a.Status == "unknown" })
}
