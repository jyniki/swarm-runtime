package engine

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
	"github.com/jyniki/swarm-runtime/internal/store"
)

var errGoalBudgetExhausted = errors.New("goal budget exhausted")

// The goals row points at the sole current run. All counters live in its
// transactional snapshot, so claiming a new run and inheriting its
// allowance cannot race the commit of a receipt or an idempotency key.
func reserveGoal(tx *store.Tx, r *Run, creating bool) error {
	g := r.Goal
	current, err := tx.GoalRun(g.ID)
	if err == nil && current == "" && creating {
		return tx.ClaimGoal(g.ID, r.ID, "")
	}
	if err != nil {
		return err
	}
	if !creating {
		if current != r.ID {
			return errors.New("superseded goal run")
		}
		return nil
	}
	var body []byte
	if err = tx.RunBody(current, &body); err != nil {
		return err
	}
	var old Run
	if err = json.Unmarshal(body, &old); err != nil {
		return err
	}
	if old.Goal == nil || old.Goal.ID != g.ID || old.working() || !one(old.State, "ready", "cancelled") {
		return errors.New("goal already active")
	}
	if old.Path != r.Path || old.Origin != r.Origin || old.Request.Project != r.Request.Project || old.Request.Base != r.Request.Base || old.ModelPolicy != r.ModelPolicy || old.WorkerModel != r.WorkerModel || old.WorkerProtocol != r.WorkerProtocol || old.Request.Mode != r.Request.Mode || old.Request.Commander != r.Request.Commander || digest(jsonBytes(old.Goal.CheckManifest)) != digest(jsonBytes(g.CheckManifest)) || grantDigest(old.Request.Policy) != grantDigest(r.Request.Policy) || digest(jsonBytes(old.Request.Checks)) != digest(jsonBytes(r.Request.Checks)) {
		return errors.New("goal grant, project, checks or baseline changed")
	}
	for _, a := range old.Attempts {
		if a.Status == "unknown" {
			return errors.New("unresolved prior goal outcome")
		}
	}
	if old.State == "ready" && old.Request.Goal == r.Request.Goal && old.Request.Acceptance == r.Request.Acceptance && digest(jsonBytes(old.Request.Policy)) == digest(jsonBytes(r.Request.Policy)) {
		return errors.New("goal already delivered")
	}
	old.archivePlan("new_run")
	g.History = old.Goal.History
	g.RepairLog = old.Goal.RepairLog
	g.Revision = old.Goal.Revision + 1
	g.AttemptsUsed = old.Goal.AttemptsUsed
	used := max(old.Requests, countRequests(old.ID))
	if old.Goal.PriorRequests < 0 || used >= requestCeiling(g.Budget.MaxRequests)-old.Goal.PriorRequests {
		return errGoalBudgetExhausted
	}
	g.PriorRequests = old.Goal.PriorRequests + used
	g.Repairs, g.LastGap = old.Goal.Repairs, old.Goal.LastGap
	r.Deadline = old.Deadline
	if !lifecycle.Allows(g.Budget.MaxAttempts, g.AttemptsUsed, 1) || r.expired() {
		return errGoalBudgetExhausted
	}
	for i := range g.Decisions {
		g.Decisions[i].Expires = r.deadlineWithin(time.Hour).UTC().Format(time.RFC3339Nano)
	}
	return tx.ClaimGoal(g.ID, r.ID, current)
}

// A new, explicitly submitted target revision may change its outcome criteria,
// but cannot expand permissions or reset the budget inherited by the new run.
func grantDigest(policy *GoalPolicy) string {
	if policy == nil {
		return ""
	}
	grant := *policy
	grant.Criteria = nil
	grant.CriterionChecks = nil
	return digest(jsonBytes(grant))
}
