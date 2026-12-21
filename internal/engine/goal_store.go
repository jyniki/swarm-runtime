package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The goals row points at the sole current run. All counters live in its
// transactional snapshot, so claiming a new run and inheriting its
// allowance cannot race the commit of a receipt or an idempotency key.
func reserveGoal(tx *sql.Tx, r *Run, creating bool) error {
	g := r.Goal
	var current string
	err := tx.QueryRow("SELECT run FROM goals WHERE id=?", g.ID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) && creating {
		_, err = tx.Exec("INSERT INTO goals(id,run) VALUES(?,?)", g.ID, r.ID)
		return err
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
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", current).Scan(&body); err != nil {
		return err
	}
	var old Run
	if err = json.Unmarshal(body, &old); err != nil {
		return err
	}
	if old.Goal == nil || old.Goal.ID != g.ID || old.working() || !one(old.State, "ready", "cancelled") {
		return errors.New("goal already active")
	}
	if old.Path != r.Path || old.Origin != r.Origin || old.Request.Project != r.Request.Project || old.Request.Base != r.Request.Base || old.ModelPolicy != r.ModelPolicy || old.Request.Mode != r.Request.Mode || old.Request.Commander != r.Request.Commander || digest(jsonBytes(old.Goal.CheckManifest)) != digest(jsonBytes(g.CheckManifest)) || grantDigest(old.Request.Policy) != grantDigest(r.Request.Policy) || digest(jsonBytes(old.Request.Checks)) != digest(jsonBytes(r.Request.Checks)) {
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
	g.PriorRequests = old.Goal.PriorRequests + max(old.Requests, countRequests(old.ID))
	g.Repairs, g.LastGap = old.Goal.Repairs, old.Goal.LastGap
	r.Deadline = old.Deadline
	if g.AttemptsUsed >= g.Budget.MaxAttempts || g.PriorRequests >= g.Budget.MaxRequests || r.Deadline <= time.Now().Unix() {
		return errors.New("goal budget exhausted")
	}
	for i := range g.Decisions {
		g.Decisions[i].Expires = minTime(time.Unix(r.Deadline, 0), time.Now().Add(time.Hour)).UTC().Format(time.RFC3339Nano)
	}
	_, err = tx.Exec("UPDATE goals SET run=? WHERE id=? AND run=?", r.ID, g.ID, current)
	return err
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
