package engine

import (
	"encoding/json"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
)

func (r *Run) lifecycle() lifecycle.Run {
	return lifecycle.Run{State: r.State, Epoch: r.Epoch, Revision: r.Revision, Goal: r.Goal != nil, CancelRequested: r.CancelRequested, Unknown: r.hasUnknown()}
}

func (r *Run) currentQuotaFailure() *Attempt {
	for _, a := range r.Attempts {
		if a.Status == "failed" && a.Epoch == r.Epoch && a.Revision == r.Revision && a.modelFailure() == "quota_exhausted" && r.latest(a.Task) == a {
			return a
		}
	}
	return nil
}

func applyReceipt(r *Run, x *Attempt) {
	if r.Goal != nil && x.Status != "done" {
		x.FailureClass = r.faultClass(x)
	}
	switch r.lifecycle().Receipt(x.Kind, x.Status, x.Epoch, x.Revision) {
	case lifecycle.Unresolved:
		x.Status = "unknown"
		if r.canIsolateUnknown(x) {
			return
		}
		r.State = "blocked"
		r.Reason = "unknown outcome: " + x.ID
		return
	case lifecycle.Cancelled:
		x.Status = "cancelled"
		return
	case lifecycle.Superseded:
		x.Status = "superseded"
		return
	case lifecycle.Failed:
		if prior := r.blockingAttempt(); prior != nil && prior.Kind == "worker" && prior.modelFailure() == "quota_exhausted" {
			return
		}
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
