package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
	"github.com/jyniki/swarm-runtime/internal/recovery"
)

func (en *Engine) command(id string, cmd Command, key string) (*Run, error) {
	return en.commandContext(context.Background(), id, cmd, key)
}
func (en *Engine) commandContext(ctx context.Context, id string, cmd Command, key string) (*Run, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	return en.commandLocked(ctx, id, cmd, key)
}
func (en *Engine) commandLocked(ctx context.Context, id string, cmd Command, key string) (*Run, error) {
	if en.stop {
		return nil, errors.New("coordinator stopping")
	}
	identity := cmd
	// CLI re-resolves the current snapshot before submitting a logical command.
	// A scoped client supplies a frozen version and must replay that exact input.
	if !strings.HasPrefix(key, "scoped:") {
		identity.Epoch = 0
		identity.Revision = 0
	}
	fp := digest(append([]byte(id), jsonBytes(identity)...))
	if old, e := en.store.replay(key, fp); old != nil || e != nil {
		return old, e
	}
	snap, e := en.store.snapshot(id)
	r := snap.Run
	if e != nil {
		return nil, e
	}
	if err := r.lifecycle().Allow(cmd.Op, cmd.Epoch, cmd.Revision); err != nil {
		return nil, err
	}
	bad := errors.New("command not valid in current state")
	switch cmd.Op {
	case "decide":
		if e = r.decide(cmd); e != nil {
			return nil, e
		}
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
		r.Goal.Reset(time.Now())
		r.State = "cancelling"
		r.CancelRequested = true
		r.Pending = ""
		r.Epoch++
	case "message":
		if cmd.Value == "" || len(cmd.Value) > 16000 || r.Request.Commander == "manual" || one(r.State, "switching", "revising") {
			return nil, bad
		}
		if r.Goal != nil && cmd.Task != "" {
			if prior, err := en.checkLocked(ctx, snap, cmd, key, fp); prior != nil || err != nil {
				return prior, err
			}
		}
		if r.Goal != nil {
			if r.Goal.Accepted {
				return nil, errors.New("accepted goal is closed")
			}
			r.archivePlan("user_revision")
			r.Goal.Revision++
			r.Goal.Reset(time.Now())
		}
		r.Instructions = append(r.Instructions, cmd.Value)
		r.RevisionPending = true
		r.State = "revising"
		r.Pending = ""
		r.Epoch++
	case "switch":
		return nil, errors.New("unsupported commander: only Codex is enabled")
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
		if quota := r.currentQuotaFailure(); quota != nil && quota != a {
			return nil, bad
		}
		if r.Goal != nil {
			if !lifecycle.Allows(r.Goal.Budget.MaxRepairs, r.Goal.Repairs, 1) || a.FailureClass != "reconciled_inactive" || a.Epoch != r.Epoch {
				return nil, bad
			}
			r.Goal.Repairs++
			r.recordRepair(a, "reconciled_inactive", r.gapKey(a), "explicit_retry", 0)
		}
		a.Status = "superseded"
		r.State = "queued"
		r.Reason = ""
	case "reconcile":
		if r.State != "blocked" || r.working() || cmd.Value != "confirmed-inactive" {
			return nil, bad
		}
		found := false
		for _, a := range r.Attempts {
			if a.ID == cmd.Task && a.Status == "unknown" {
				if !r.CancelRequested && r.needsWorkerReceipt(a) {
					return nil, recovery.ErrUnknown
				}
				a.Status = "failed"
				if r.Goal != nil {
					a.Error = "confirmed inactive"
					a.FailureClass = "reconciled_inactive"
				}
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
	case "approve", "recover", "accept", "retry-review":
		if prior, err := en.checkLocked(ctx, snap, cmd, key, fp); prior != nil || err != nil {
			return prior, err
		}
	default:
		return nil, bad
	}
	if one(cmd.Op, "reconcile", "recover") && !r.CancelRequested && !r.hasUnknown() {
		if r.RevisionPending {
			r.State = "revising"
			r.Reason = ""
		} else if quota := r.currentQuotaFailure(); quota != nil {
			r.State = "blocked"
			r.Reason = quota.Task + ": " + quota.Error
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

// Only SQL and the final mutation need the coordinator lock. The event cursor
// also fences commands like reconcile that do not bump the epoch or revision.
func (en *Engine) checkLocked(ctx context.Context, snap runSnapshot, cmd Command, key, fp string) (*Run, error) {
	epoch, revision, state := snap.Epoch, snap.Revision, snap.State
	prior, err := en.probeLocked(ctx, "run:"+snap.ID, key, fp, func(probe context.Context) error {
		return en.checkSnapshot(probe, snap.Run, cmd)
	})
	if prior != nil || err != nil {
		return prior, err
	}
	latest, err := en.store.snapshot(snap.ID)
	if err != nil {
		return nil, err
	}
	if latest.EventCursor != snap.EventCursor || latest.Epoch != epoch || latest.Revision != revision || latest.State != state {
		return nil, errors.New("run changed during verification; inspect before retrying")
	}
	return nil, nil
}

// No engine state is modified here. The store and live slots are off limits.
func (en *Engine) checkSnapshot(ctx context.Context, r *Run, cmd Command) error {
	switch cmd.Op {
	case "retry-review":
		if err := en.retryReview(ctx, r, cmd); err != nil {
			return err
		}
	case "message":
		if r.Goal == nil || !r.Goal.Verified || r.Goal.Accepted || cmd.Task != r.Goal.DeliveryHash || !r.checksMatch(en.c) {
			return errors.New("feedback bound to outdated delivery")
		}
		if err := r.validateAcceptance(); err != nil {
			return err
		}
		if err := verifyDelivery(ctx, r); err != nil {
			return err
		}
		if err := validateReviewFeedback(r, cmd); err != nil {
			return err
		}
	case "accept":
		if !r.checksMatch(en.c) || r.Goal == nil || r.State != "ready" || !r.Goal.Verified || r.Goal.Accepted || cmd.Value == "" || cmd.Value != r.Goal.DeliveryHash {
			return errors.New("unverified or outdated delivery")
		}
		if e := r.validateAcceptance(); e != nil {
			return e
		}
		if err := checkProject(ctx, en.c, r); err != nil {
			return err
		}
		if err := verifyDelivery(ctx, r); err != nil {
			return err
		}
		r.Goal.Accepted = true
	case "approve":
		if r.State != "awaiting_review" || cmd.Value == "" || r.Request.Commander != "manual" {
			return errors.New("command not valid in current state")
		}
		if e := verifyDelivery(ctx, r); e != nil {
			return e
		}
		r.State = "ready"
		r.Phase = "complete"
		r.Summary = cmd.Value
	case "recover":
		if r.State != "blocked" || r.working() {
			return errors.New("command not valid in current state")
		}
		var target *Attempt
		for _, a := range r.Attempts {
			if a.ID == cmd.Task && a.Status == "unknown" && a.Node != "local" {
				target = a
			}
		}
		if target == nil {
			return errors.New("command not valid in current state")
		}
		n, ok := en.c.Nodes[target.Node]
		if !ok {
			return errors.New("command not valid in current state")
		}
		raw, err := os.ReadFile(filepath.Join(attemptDir(r, target), "dispatch.json"))
		if err != nil {
			return err
		}
		var job dispatch
		if err := decode(raw, &job); err != nil || job.ID != target.ID || job.Run != r.ID || job.Project != r.Request.Project || job.Base != r.Request.Base || job.Origin != r.Origin || job.Task.ID != target.Task {
			return errors.New("saved dispatch does not match this attempt")
		}
		if err := r.verifyWorkerInput(target, &job); err != nil {
			return err
		}
		var outcome Result
		if one(r.task(target.Task).Action, "", "jcode") {
			grants, grantErr := loadWorkerGrants(attemptDir(r, target), raw)
			if grantErr != nil || job.ModelPolicy == "" || job.ModelPolicy != r.ModelPolicy || job.ModelAccess != n.modelAccess() || job.WorkerModel != r.WorkerModel || job.WorkerProtocol != r.WorkerProtocol {
				return recovery.ErrUnknown
			}
			outcome, err = lookupWorkerReceipt(ctx, n, raw, grants)
		} else {
			outcome, err = sshCall(ctx, n, "node-receipt", raw)
		}
		if err == nil {
			err = receiveCandidate(ctx, n, r, target, &outcome)
		}
		if errors.Is(err, recovery.ErrUnknown) {
			return err
		}
		target.Result = outcome
		target.Ended = now()
		target.Error = ""
		target.FailureClass = ""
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
	default:
		return errors.New("unsupported verification")
	}
	return ctx.Err()
}
