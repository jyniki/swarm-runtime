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
	"strings"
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
	mu         sync.Mutex
	store      *Store
	c          Config
	live       map[string]slot
	unrecorded map[string]bool
	wg         sync.WaitGroup
	wake       chan struct{}
	stop       bool
}

func engine(c Config) (*Engine, error) {
	s, e := openStore()
	if e != nil {
		return nil, e
	}
	en := &Engine{store: s, c: c, live: map[string]slot{}, unrecorded: map[string]bool{}, wake: make(chan struct{}, 1)}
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
func (en *Engine) create(ctx context.Context, q Request, key string) (*Run, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	return en.createLocked(ctx, q, key, nil)
}
func (en *Engine) createLocked(ctx context.Context, q Request, key string, binding *sessionBinding) (*Run, error) {
	fp := digest(jsonBytes(q))
	if prior, e := en.store.replay(key, fp); prior != nil || e != nil {
		return prior, e
	}
	if q.Commander == "" {
		q.Commander = en.c.Commander
	}
	if q.Mode == "" {
		q.Mode = "auto"
	}
	if !one(q.Mode, "local", "remote", "hybrid", "auto") || !one(q.Commander, "codex", "claude-code", "manual") || q.Goal == "" || len(q.Goal) > 20000 {
		return nil, errors.New("invalid goal, mode or commander")
	}
	if q.Commander == "manual" && len(q.Tasks) == 0 {
		return nil, errors.New("manual commander requires explicit tasks")
	}
	for _, check := range en.c.DefaultChecks[q.Project] {
		if !one(check, q.Checks...) {
			q.Checks = append(q.Checks, check)
		}
	}
	if en.c.RequireChecks && len(q.Checks) == 0 {
		return nil, errors.New("verification required: configure project_checks or pass --checks")
	}
	for _, check := range q.Checks {
		if len(en.c.Checks[check]) == 0 {
			return nil, errors.New("unregistered verification check: " + check)
		}
	}
	path, e := resolve(ctx, en.c, q.Project)
	if e != nil {
		return nil, e
	}
	q.Base, e = verifyBase(ctx, path, q.Base)
	if e != nil {
		return nil, e
	}
	if len(q.Tasks) > 0 {
		if e = validatePlan(en.c, q, q.Tasks, false); e != nil {
			return nil, e
		}
	}
	r := &Run{ID: uid(), Created: now(), Path: path, Origin: origin(ctx, path), Request: q, State: "queued", Epoch: 1, Revision: 1, Phase: "plan", Tasks: q.Tasks, Selections: map[string]string{}, Deadline: time.Now().Unix() + int64(en.c.MaxSeconds)}
	if len(r.Tasks) > 0 {
		r.Phase = "execute"
	}
	if e = os.MkdirAll(runDir(r.ID), 0700); e != nil {
		return nil, e
	}
	e = en.store.save(r, "created", map[string]any{"base": q.Base, "source": q.Source}, change{key: key, fingerprint: fp, source: q.Source, ref: q.Reference, binding: binding})
	en.notify()
	return r, e
}
func (en *Engine) command(id string, cmd Command, key string) (*Run, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	return en.commandLocked(id, cmd, key)
}
func (en *Engine) commandLocked(id string, cmd Command, key string) (*Run, error) {
	identity := cmd
	identity.Epoch = 0
	identity.Revision = 0
	fp := digest(append([]byte(id), jsonBytes(identity)...))
	if old, e := en.store.replay(key, fp); old != nil || e != nil {
		return old, e
	}
	r, e := en.store.get(id)
	if e != nil {
		return nil, e
	}
	if cmd.Epoch != r.Epoch || cmd.Revision != r.Revision {
		return nil, errors.New("stale commander epoch or task revision")
	}
	if one(r.State, "cancelled", "cancelling") && cmd.Op != "bind" {
		return nil, errors.New("cancelled run")
	}
	bad := errors.New("command not valid in current state")
	switch cmd.Op {
	case "bind":
		if !safeID.MatchString(cmd.Source) || cmd.Reference == "" {
			return nil, bad
		}
	case "pause":
		if !one(r.State, "running", "queued") {
			return nil, bad
		}
		r.State = "pausing"
	case "resume":
		if r.State == "blocked" && strings.HasPrefix(r.Reason, admissionPrefix) {
			if r.working() {
				return nil, bad
			}
			if err := diskAdmission(en.c); err != nil {
				return nil, err
			}
		} else if r.State != "paused" {
			return nil, bad
		}
		r.State = "queued"
		r.Reason = ""
	case "cancel":
		r.State = "cancelling"
		r.CancelRequested = true
		r.Pending = ""
		r.Epoch++
	case "message":
		if cmd.Value == "" || len(cmd.Value) > 16000 || r.Request.Commander == "manual" || one(r.State, "switching", "revising") {
			return nil, bad
		}
		r.Instructions = append(r.Instructions, cmd.Value)
		r.State = "revising"
		r.Pending = ""
		r.Epoch++
	case "switch":
		if !one(cmd.Value, "codex", "claude-code") || one(r.State, "switching", "revising", "ready") || cmd.Value == r.Request.Commander {
			return nil, bad
		}
		r.Pending = cmd.Value
		r.State = "switching"
		r.Epoch++
	case "select":
		if r.State != "choosing" || r.task(cmd.Value).Candidate == "" {
			return nil, bad
		}
		r.Selections[r.task(cmd.Value).Candidate] = cmd.Value
		r.State = "queued"
	case "retry":
		if !one(r.State, "blocked", "paused") || r.working() {
			return nil, bad
		}
		a := r.latest(cmd.Task)
		if a == nil || a.Status != "failed" {
			return nil, bad
		}
		a.Status = "superseded"
		r.State = "queued"
		r.Reason = ""
	case "recover":
		if r.State != "blocked" || r.working() {
			return nil, bad
		}
		var target *Attempt
		for _, a := range r.Attempts {
			if a.ID == cmd.Task && a.Status == "unknown" && a.Node != "local" {
				target = a
			}
		}
		if target == nil {
			return nil, bad
		}
		n, ok := en.c.Nodes[target.Node]
		if !ok {
			return nil, bad
		}
		raw, err := os.ReadFile(filepath.Join(attemptDir(r, target), "dispatch.json"))
		if err != nil {
			return nil, err
		}
		retryCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		outcome, err := sshCall(retryCtx, n, "node-receipt", raw)
		if err == nil {
			err = receiveCandidate(retryCtx, n, r, target, &outcome)
		}
		if errors.Is(err, uncertain) {
			return nil, err
		}
		target.Result = outcome
		target.Ended = now()
		target.Error = ""
		target.Status = "done"
		r.State = "queued"
		r.Reason = ""
		if err != nil {
			target.Status = "failed"
			target.Error = err.Error()
		}
		applyReceipt(r, target)
		if r.CancelRequested {
			r.State = "cancelling"
		}
		for _, a := range r.Attempts {
			if a.Status == "unknown" {
				r.State = "blocked"
				r.Reason = "another receipt outstanding"
			}
		}
	case "reconcile":
		if r.State != "blocked" || r.working() || cmd.Value != "confirmed-inactive" {
			return nil, bad
		}
		found := false
		for _, a := range r.Attempts {
			if a.ID == cmd.Task && a.Status == "unknown" {
				a.Status = "failed"
				found = true
			}
		}
		if !found {
			return nil, bad
		}
		r.Reason = "inactive confirmed; explicit retry required"
		if r.CancelRequested {
			r.State = "cancelling"
			for _, x := range r.Attempts {
				if x.Status == "unknown" {
					r.State = "blocked"
				}
			}
		}
	case "approve":
		if r.State != "awaiting_review" || cmd.Value == "" || r.Request.Commander != "manual" {
			return nil, bad
		}
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if e := verifyDelivery(ctx, r); e != nil {
			return nil, e
		}
		r.State = "ready"
		r.Phase = "complete"
		r.Summary = cmd.Value
	default:
		return nil, bad
	}
	if cmd.Op != "reconcile" && cmd.Op != "recover" && cmd.Op != "bind" {
		for _, a := range r.Attempts {
			if a.Status == "unknown" {
				return nil, errors.New("resolve unknown outcome first")
			}
		}
	}
	if cmd.Op != "bind" {
		cmd.Source = ""
		cmd.Reference = ""
	}
	e = en.store.save(r, "command."+cmd.Op, cmd, change{key: key, fingerprint: fp, source: cmd.Source, ref: cmd.Reference})
	if e == nil && cmd.Op == "cancel" {
		for _, s := range en.live {
			if s.run == id {
				s.cancel()
			}
		}
	}
	en.notify()
	return r, e
}
func (en *Engine) loop(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			en.mu.Lock()
			en.stop = true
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
		r.Delivery = ""
		r.Summary = ""
		r.Selections = map[string]string{}
		return en.state(r, "queued", "replan from pinned base; previous artifacts retained")
	}
	if r.State == "switching" {
		if r.working() {
			return nil
		}
		return en.launch(r, "handoff", Task{ID: "@handoff"}, "local")
	}
	for _, a := range r.Attempts {
		if a.Revision == r.Revision && one(a.Status, "failed", "unknown") {
			return en.state(r, "blocked", a.Task+": "+a.Error)
		}
	}
	if r.Phase == "execute" {
		complete := true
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
				if x := r.latest(other.ID); x != nil && x.Status == "running" && plan.Overlap(t.Write, other.Write) && (t.Candidate == "" || t.Candidate != other.Candidate) {
					ready = false
				}
			}
			if ready {
				node, e := en.node(r, t)
				if e != nil {
					return en.state(r, "blocked", e.Error())
				}
				if e = en.launch(r, "worker", t, node); e != nil || r.State == "blocked" {
					return e
				}
			}
		}
		if !complete {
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
	if len(r.Attempts) >= en.c.MaxAttempts {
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
	ctx, cancel := context.WithDeadline(context.Background(), minTime(time.Now().Add(time.Duration(en.c.Timeout)*time.Second), time.Unix(r.Deadline, 0)))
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
				x.Result, e = runWorker(ctx, en.c, &snap, t, &x)
			case "integration":
				x.Result, e = integrate(ctx, en.c, &snap, &x)
			default:
				x.Result, e = commander(ctx, en.c, &snap, &x)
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
	if x.Status == "unknown" {
		r.State = "blocked"
		r.Reason = "unknown outcome: " + x.ID
		return
	}
	if r.State == "cancelling" || r.CancelRequested {
		x.Status = "cancelled"
		return
	}
	if x.Revision != r.Revision || x.Kind != "worker" && x.Epoch != r.Epoch {
		x.Status = "superseded"
		return
	}
	if x.Status != "done" {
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
		r.Phase = "execute"
	case "selection":
		_ = json.Unmarshal([]byte(x.Result.Text), &r.Selections)
	case "integration":
		r.Delivery = x.Result.Path
		r.Phase = "review"
	case "review":
		r.Summary = x.Result.Text
		if x.Result.Passed {
			r.Phase = "complete"
			r.State = "ready"
		} else {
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
