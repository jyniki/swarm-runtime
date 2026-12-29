package engine

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/internal/plan"
	"github.com/jyniki/swarm-runtime/internal/scheduler"
)

type slot struct {
	run, node, kind string
	write           bool
	cancel          context.CancelFunc
	quota           *workerQuota
}
type Engine struct {
	executors   executors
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
	registry, e := buildAdapterRegistry(c)
	if e != nil {
		return nil, e
	}
	c.adapters = registry
	s, e := openStore()
	if e != nil {
		return nil, e
	}
	en := &Engine{
		executors:  defaultExecutors(),
		store:      s,
		probes:     make(map[string]*pendingProbe),
		admission:  make(chan struct{}, min(c.Parallel, 8)),
		c:          c,
		live:       map[string]slot{},
		unrecorded: map[string]bool{},
		wake:       make(chan struct{}, 1),
	}
	if err := en.recoverQuestions(); err != nil {
		s.close()
		return nil, err
	}
	ids, e := s.db.IDs(false)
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
		ids, e := en.store.db.IDs(true)
		if e == nil {
			en.shareSlots = len(ids) > 1
			if en.shareSlots {
				load := map[string]int{}
				for _, s := range en.live {
					load[s.run]++
				}
				ids = scheduler.FairOrder(ids, en.lastServed, load)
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
	if state, reason, handled := r.lifecycle().Drain(r.working()); handled {
		if state == "" {
			return nil
		}
		return en.state(r, state, reason)
	}
	if !r.checksMatch(en.c) {
		return en.state(r, "blocked", "check manifest changed")
	}
	if r.Goal.Expire(time.Now()) {
		if err := en.store.record(r, "decision.expired", r.Goal.Decisions); err != nil {
			return err
		}
	}
	if r.expired() {
		return en.state(r, "blocked", "run deadline reached")
	}
	if r.State == "revising" {
		if r.working() {
			return nil
		}
		if r.hasUnknown() {
			return en.state(r, "blocked", "revision pending receipt reconciliation")
		}
		r.RevisionPending = false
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
	if r.Phase == "execute" || r.Phase == "integration" {
		if err := r.verifyReusedInputs(artifacts(r)); err != nil {
			return en.state(r, "blocked", err.Error())
		}
		for _, task := range r.Tasks {
			a := r.latest(task.ID)
			if a != nil && a.Kind == "worker" && a.Status == "done" {
				if err := r.verifyWorkerInput(a, nil); err != nil {
					return en.state(r, "blocked", task.ID+": "+err.Error())
				}
			}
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
func validRunSeconds(seconds int) bool {
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	return seconds >= 0 && int64(seconds) <= last.Unix()-time.Now().Unix()
}

func runDeadline(seconds int) int64 {
	if seconds == 0 {
		return 0
	}
	return time.Now().Unix() + int64(seconds)
}

func (r *Run) expired() bool {
	if r.Deadline == 0 {
		return r.Goal != nil && r.Goal.Budget.MaxSeconds != 0
	}
	return time.Now().Unix() >= r.Deadline
}

func (r *Run) deadlineWithin(timeout time.Duration) time.Time {
	end := time.Now().Add(timeout)
	if r.Deadline != 0 && r.Deadline <= end.Unix() {
		return time.Unix(r.Deadline, 0)
	}
	return end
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
func (r *Run) hasUnknown() bool {
	return slices.ContainsFunc(r.Attempts, func(a *Attempt) bool { return a.Status == "unknown" })
}
