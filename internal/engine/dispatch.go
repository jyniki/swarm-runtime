package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
	"github.com/jyniki/swarm-runtime/internal/recovery"
)

type workerExecutor func(context.Context, Config, *Run, Task, *Attempt) (Result, error)
type controllerExecutor func(context.Context, Config, *Run, *Attempt) (Result, error)
type executors struct {
	local, remote         workerExecutor
	controller, integrate controllerExecutor
}

func defaultExecutors() executors {
	return executors{local: localWorker, remote: remote, controller: runCommander, integrate: integrate}
}

func (e executors) execute(ctx context.Context, c Config, r *Run, t Task, a *Attempt) (Result, error) {
	if a.Kind == "worker" {
		if a.Node == "local" {
			return e.local(ctx, c, r, t, a)
		}
		if _, registered := c.Nodes[a.Node]; !registered || a.Node == "" {
			return Result{}, errors.New("unregistered worker node")
		}
		return e.remote(ctx, c, r, t, a)
	}
	if a.Node != "local" {
		return Result{}, errors.New("coordination requires local execution")
	}
	switch a.Kind {
	case "integration":
		return e.integrate(ctx, c, r, a)
	case "review", "selection", "plan", "handoff":
		return e.controller(ctx, c, r, a)
	default:
		return Result{}, errors.New("invalid attempt kind")
	}
}

func (en *Engine) liveQuotaLocked(id string) *workerQuota {
	for _, v := range en.live {
		if v.run == id && v.quota != nil {
			return v.quota
		}
	}
	return nil
}

func (en *Engine) launch(r *Run, kind string, t Task, node string) error {
	if len(en.live) >= en.c.Parallel {
		return nil
	}
	quota := en.liveQuotaLocked(r.ID)
	if quota.stopped() {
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
	usesModel := kind != "integration" && (kind != "worker" || one(t.Action, "", "jcode"))
	if usesModel {
		if quota == nil {
			quota = new(workerQuota)
		}
		config.workerQuota = quota
	}
	if g := r.Goal; g != nil {
		if !lifecycle.Allows(g.Budget.MaxAttempts, g.AttemptsUsed, 1) {
			return en.state(r, "blocked", "goal attempt budget exhausted")
		}
		config.MaxRequests = goalRequestLimit(g, config.MaxRequests)
		if usesModel && countRequests(r.ID) >= requestCeiling(config.MaxRequests) {
			return en.state(r, "blocked", "goal request budget exhausted")
		}
	}
	if r.Goal == nil && !lifecycle.Allows(en.c.MaxAttempts, len(r.Attempts), 1) {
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
	ctx, cancel := context.WithDeadline(context.Background(), r.deadlineWithin(time.Duration(en.c.Timeout)*time.Second))
	en.lastServed = r.ID
	en.live[a.ID] = slot{run: r.ID, node: node, kind: kind, write: len(t.Write) > 0, cancel: cancel, quota: config.workerQuota}
	en.wg.Add(1)
	go func(x Attempt) {
		defer en.wg.Done()
		defer cancel()
		ctx := context.WithValue(ctx, managedJob{}, true)
		e := supervise(ctx, cancel, &snap, &x, func() error {
			if x.Kind == "review" && snap.Goal != nil {
				if err := verifyDelivery(ctx, &snap); err != nil {
					return err
				}
			}
			var e error
			x.Result, e = en.executors.execute(ctx, config, &snap, t, &x)
			if e == nil && x.Kind == "review" && (snap.Goal != nil || x.Result.Passed) {
				e = verifyDelivery(ctx, &snap)
			}
			return e
		})
		x.Ended = now()
		x.Status = "done"
		if e != nil {
			x.Status = "failed"
			x.Error = trim(e.Error(), 800)
			if x.Kind == "review" && errors.Is(e, context.DeadlineExceeded) && ctx.Err() == context.DeadlineExceeded {
				deadline, _ := ctx.Deadline()
				if snap.Deadline != 0 && deadline.Equal(time.Unix(snap.Deadline, 0)) {
					x.FailureClass = "run_deadline"
				} else if x.modelFailure() == "response_truncated" {
					x.FailureClass = "review_timeout"
				}
			}
			if errors.Is(e, recovery.ErrUnknown) {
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
