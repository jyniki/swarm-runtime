package engine

import (
	"errors"
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/plan"
)

func (r *Run) archivePlan(cause string) {
	g := r.Goal
	hash := g.DeliveryHash
	if a := r.latest("@integration"); hash == "" && a != nil {
		hash = a.Result.Hash
	}
	g.History = append(g.History, GoalRevision{Run: r.ID, GoalRevision: g.Revision, Revision: r.Revision, Epoch: r.Epoch, Cause: cause, Time: now(), PlanHash: digest(jsonBytes(r.Tasks)), DeliveryHash: hash, Verified: g.Verified, Accepted: g.Accepted, Evidence: slices.Clone(g.Evidence)})
}

func (r *Run) recordRepair(a *Attempt, kind, key, action string, passed int) {
	g := r.Goal
	g.RepairLog = append(g.RepairLog, GoalRepair{Run: r.ID, GoalRevision: g.Revision, Revision: r.Revision, Task: a.Task, Attempt: a.ID, Kind: kind, Key: key, Action: action, Time: now(), PassedChecks: passed, Tests: a.Tests})
}

func (r *Run) faultClass(a *Attempt) string {
	switch {
	case a.Status == "unknown":
		return "unknown_outcome"
	case a.Kind == "review" && a.Error == "review rejected":
		return "review_rejected"
	case strings.Contains(a.Error, "budget") || strings.Contains(a.Error, "deadline"):
		return "limit"
	case strings.Contains(a.Error, "scope") || strings.Contains(a.Error, "grant") || strings.Contains(a.Error, "unauthorized"):
		return "authority"
	case r.goalRetryable(a):
		if a.Kind == "integration" {
			return "check_failed"
		}
		return "worker_failed"
	default:
		return "execution_failed"
	}
}

func (r *Run) gapKey(a *Attempt) string {
	// Rephrasing the same review or assigning a fresh task ID is not progress.
	// The signature survives restart and detects A → B → A cycles.
	content := a.Result.Hash
	task := r.task(a.Task)
	detail := ""
	switch a.Kind {
	case "review":
		if integrated := r.latest("@integration"); integrated != nil {
			content = integrated.Result.Hash
		}
	case "integration":
		detail, _, _ = strings.Cut(a.Error, " failed:")
	case "worker":
		detail = digest(jsonBytes([]any{task.Action, task.Write, task.Depends, task.Goal}))
	}
	return digest(jsonBytes([]string{r.faultClass(a), detail, content}))
}

// Reuse only a plan's independent verified writers after a rejected review.
// A changed goal or an unchanged plan must not silently reuse the failed work.
func (r *Run) reuseIndependent() {
	g := r.Goal
	if len(g.History) == 0 || g.Autonomy == "L1" || g.Autonomy == "L2" {
		return
	}
	h := g.History[len(g.History)-1]
	if h.Run != r.ID || h.Revision+1 != r.Revision || h.GoalRevision != g.Revision || h.Cause != "review_rejected" {
		return
	}
	old := *r
	old.Revision = h.Revision
	old.Epoch = h.Epoch
	previous := old.latest("@plan")
	if previous == nil || previous.Status != "done" || !previous.Result.Passed || digest(jsonBytes(previous.Result.Plan)) != h.PlanHash {
		return
	}
	old.Tasks = previous.Result.Plan
	integration := old.latest("@integration")
	if integration == nil || integration.Result.Hash != h.DeliveryHash || old.checkIntegration(integration) != nil {
		return
	}
	var changed []string
	changedTask := false
	for _, t := range r.Tasks {
		if digest(jsonBytes(old.task(t.ID))) != digest(jsonBytes(t)) {
			changed = append(changed, t.Write...)
			changedTask = true
		}
	}
	if !changedTask {
		return
	}
	for _, t := range r.Tasks {
		if len(t.Depends) > 0 || len(t.Write) == 0 || t.Candidate != "" || plan.Overlap(t.Write, changed) || digest(jsonBytes(t)) != digest(jsonBytes(old.task(t.ID))) {
			continue
		}
		a := old.latest(t.ID)
		if a == nil || !one(a.Kind, "worker", "reuse") || a.Node != "local" || a.Epoch != old.Epoch || a.Status != "done" || !a.Result.Passed || len(a.Result.Hash) != 64 || len(a.Result.Files) == 0 || a.Result.Patch == "" {
			continue
		}
		// A reuse record references the immutable candidate, not its model calls.
		// applyInputs verifies the original hash before every replay. All checks
		// and controller review run again on the new combined tree.
		res := a.Result
		res.Routes = nil
		res.JcodeWriteCalls = 0
		res.SharedTrace = nil
		res.Session = ""
		stamp := now()
		r.Attempts = append(r.Attempts, &Attempt{ID: uid(), Kind: "reuse", ReusedFrom: a.ID, Node: a.Node, Task: t.ID, Epoch: r.Epoch, Revision: r.Revision, Status: "done", Started: stamp, Ended: stamp, Result: res})
	}
}

func (r *Run) checkIntegration(a *Attempt) error {
	if a.Status != "done" || !a.Result.Passed || len(a.Result.Hash) != 64 || len(a.Result.Files) == 0 || a.Result.Path == "" || len(r.Request.Checks) == 0 || a.Epoch != r.Epoch || a.Revision != r.Revision {
		return errors.New("missing verified worktree evidence")
	}
	if passed := r.passedChecks(a); passed < len(r.Request.Checks) {
		return errors.New("missing check evidence: " + r.Request.Checks[passed])
	}
	return nil
}
