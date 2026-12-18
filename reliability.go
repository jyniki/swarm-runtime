package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"swarm/internal/plan"
)

const heartbeatPeriod = 3 * time.Second
const leaseTTL = 15 * time.Second

type attemptLease struct {
	Run      string    `json:"run"`
	ID       string    `json:"attempt"`
	Node     string    `json:"node"`
	Epoch    int       `json:"epoch"`
	Revision int       `json:"revision"`
	PID      int       `json:"coordinator_pid"`
	Beat     time.Time `json:"heartbeat"`
	Expires  time.Time `json:"lease_until"`
	Deadline time.Time `json:"deadline"`
	Closed   bool      `json:"closed"`
}

func (l *attemptLease) write(path string, closing bool) error {
	l.Closed = closing
	l.Beat = time.Now().UTC()
	l.Expires = minTime(l.Beat.Add(leaseTTL), l.Deadline)
	if closing {
		l.Expires = l.Beat
	}
	return atomicFile(path, jsonBytes(l))
}

// Lease files attest the local coordinator's continued ownership of a worker,
// not remote execution progress. No stale or missing lease authorizes replay.
func supervise(ctx context.Context, cancel context.CancelFunc, r *Run, a *Attempt, fn func() error) error {
	deadline, _ := ctx.Deadline()
	lease := attemptLease{Run: r.ID, ID: a.ID, Node: a.Node, Epoch: a.Epoch, Revision: a.Revision, PID: os.Getpid(), Deadline: deadline.UTC()}
	path := filepath.Join(attemptDir(r, a), "lease.json")
	if err := lease.write(path, false); err != nil {
		return fmt.Errorf("lease acquisition failed before dispatch: %w", err)
	}
	stop := make(chan struct{})
	heartbeat := make(chan error, 1)
	go func() {
		t := time.NewTicker(heartbeatPeriod)
		defer t.Stop()
		for {
			select {
			case <-stop:
				heartbeat <- nil
				return
			case <-t.C:
				if err := lease.write(path, false); err != nil {
					cancel()
					heartbeat <- fmt.Errorf("lease renewal failed: %w", err)
					return
				}
			}
		}
	}()
	err := fn()
	close(stop)
	if renewal := <-heartbeat; renewal != nil {
		err = errors.Join(err, renewal, uncertain)
	}
	if e := lease.write(path, true); e != nil {
		err = errors.Join(err, e, uncertain)
	}
	return err
}

// After restart match *all* identity fields copied from the original dispatch.
// A matching task name cannot authorize adopting a different attempt or file.
func recoverAttempt(r *Run, a *Attempt, c Config) (Attempt, error) {
	var saved Attempt
	b, err := os.ReadFile(filepath.Join(attemptDir(r, a), "receipt.json"))
	if err != nil {
		return saved, err
	}
	if err = decode(b, &saved); err != nil {
		return saved, err
	}
	if saved.ID != a.ID || saved.Epoch != a.Epoch || saved.Revision != a.Revision || saved.Task != a.Task || saved.Kind != a.Kind || saved.Node != a.Node || saved.Started != a.Started || !one(saved.Status, "done", "failed", "unknown") {
		return saved, errors.New("receipt does not match dispatch")
	}
	start, e1 := time.Parse(time.RFC3339Nano, saved.Started)
	end, e2 := time.Parse(time.RFC3339Nano, saved.Ended)
	if e1 != nil || e2 != nil || end.Before(start) {
		return saved, errors.New("invalid receipt timestamps")
	}
	if r.Goal != nil && !r.checksMatch(c) {
		return saved, errors.New("goal checks changed before receipt recovery")
	}
	if saved.Status != "done" {
		return saved, nil
	}
	res := saved.Result
	switch a.Kind {
	case "worker", "integration":
		if !res.Passed {
			return saved, errors.New("missing pass evidence")
		}
		patch := "candidate.patch"
		scope := r.task(a.Task).Write
		if a.Kind == "integration" {
			patch = "review.patch"
			scope = nil
			for _, accepted := range artifacts(r) {
				scope = append(scope, accepted.Result.Files...)
			}
			expected := filepath.Join(expand(c.Worktrees), "swarm-"+a.ID, r.Request.Project)
			if res.Path != expected {
				return saved, errors.New("invalid delivery path")
			}
		} else if len(scope) > 0 && len(res.Files) == 0 {
			return saved, errors.New("missing write evidence")
		}
		if len(res.Files) == 0 && (res.Patch != "" || res.Hash != "") {
			return saved, errors.New("unexpected patch without files")
		}
		if len(res.Files) > 0 {
			if res.Patch != filepath.Join(attemptDir(r, a), patch) {
				return saved, errors.New("invalid patch path")
			}
			for _, p := range res.Files {
				if !plan.ValidPath(p) || !plan.Within(p, scope) {
					return saved, errors.New("recovered patch outside allowed scope")
				}
			}
			info, e := os.Lstat(res.Patch)
			if e != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 16<<20 {
				return saved, errors.New("missing or invalid candidate")
			}
			b, e := os.ReadFile(res.Patch)
			if e != nil || digest(b) != res.Hash {
				return saved, errors.New("corrupt candidate")
			}
		}
		if a.Kind == "integration" && a.Epoch == r.Epoch && a.Revision == r.Revision && !r.CancelRequested {
			// Verify against the same staged tree as the original check, without
			// mutating the recovering Run or staging later edits.
			verified := *r
			verified.Delivery = res.Path
			verified.Attempts = slices.Clone(r.Attempts)
			for i, x := range verified.Attempts {
				if x.ID == saved.ID {
					verified.Attempts[i] = &saved
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err = verifyDelivery(ctx, &verified); err != nil {
				return saved, err
			}
		}
	case "plan":
		if !res.Passed {
			return saved, errors.New("unaccepted plan")
		}
		if e := validatePlan(c, r.Request, res.Plan, true); e != nil {
			return saved, e
		}
	case "review":
		if res.Passed && a.Epoch == r.Epoch && a.Revision == r.Revision && !r.CancelRequested {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if e := verifyDelivery(ctx, r); e != nil {
				return saved, e
			}
		}
	case "selection":
		var chosen map[string]string
		if err = decode([]byte(res.Text), &chosen); err != nil {
			return saved, err
		}
		if err = plan.ValidateSelection(r.Tasks, chosen, res.Passed); err != nil {
			return saved, err
		}
	case "handoff":
		if !r.CancelRequested && !one(r.Pending, "codex", "claude-code") {
			return saved, errors.New("missing handoff target")
		}
	default:
		return saved, errors.New("invalid attempt kind")
	}
	return saved, nil
}

func (en *Engine) repair(r *Run) error {
	var recovered []string
	for _, a := range r.Attempts {
		if a.Status != "running" {
			continue
		}
		if _, live := en.live[a.ID]; live {
			continue
		}
		saved, err := recoverAttempt(r, a, en.c)
		if err != nil {
			a.Status = "unknown"
			a.Error = "no usable receipt: " + trim(err.Error(), 320)
		} else {
			*a = saved
		}
		applyReceipt(r, a)
		recovered = append(recovered, a.ID)
	}
	if len(recovered) == 0 {
		return nil
	}
	if i := slices.IndexFunc(r.Attempts, func(a *Attempt) bool { return a.Status == "unknown" && !r.canIsolateUnknown(a) }); i >= 0 {
		r.State = "blocked"
		r.Reason = "outcome unknown: inspect before reconciling " + r.Attempts[i].ID
	}
	r.Requests = countRequests(r.ID)
	return en.store.record(r, "recovered", map[string]any{"state": r.State, "attempts": recovered})
}

// A failed SQLite commit after writing receipt.json must not leave an
// unowned running attempt spinning forever. Retry accounting, never the job.
func (en *Engine) repairUnrecorded() {
	for id := range en.unrecorded {
		r, e := en.store.get(id)
		if e == nil {
			e = en.repair(r)
		}
		if e != nil {
			log.Printf("pending receipt %s: %v", id, e)
			continue
		}
		delete(en.unrecorded, id)
	}
}
