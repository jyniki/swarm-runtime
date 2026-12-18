package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// A decision may withhold one branch of a plan without withholding its peers.
// Keep waiting runs visible to the scheduler solely for expiry and deadlines.
func (en *Engine) waitForDecision(r *Run) error {
	for _, d := range r.Goal.Decisions {
		if d.Revision == r.Revision && d.Status == "pending" {
			if r.State == "waiting" {
				return nil
			}
			return en.state(r, "waiting", "decision required")
		}
	}
	return en.state(r, "blocked", "decision rejected or expired")
}

func (r *Run) expireDecisions() bool {
	changed := false
	if r.Goal == nil {
		return false
	}
	for i := range r.Goal.Decisions {
		d := &r.Goal.Decisions[i]
		if d.Status != "pending" {
			continue
		}
		expiry, err := time.Parse(time.RFC3339Nano, d.Expires)
		if err != nil || !time.Now().Before(expiry) {
			d.Status = "expired"
			changed = true
		}
	}
	return changed
}

func (r *Run) resetGoal() {
	g := r.Goal
	if g == nil {
		return
	}
	for i := range g.Decisions {
		if g.Decisions[i].Status == "pending" {
			g.Decisions[i].Status = "superseded"
		}
	}
	g.Verified, g.Accepted, g.DeliveryHash = false, false, ""
	g.Evidence = []GoalEvidence{}
}

func (r *Run) stopGoal(reason string) {
	r.State = "blocked"
	r.Reason = reason
}

// Keep all failed attempts for audit. Only a superseded, known failure can
// be retried automatically. Unknown effects retain their original identity.
func (r *Run) repairGoal(x *Attempt) {
	g := r.Goal
	reason := x.Error
	if x.Kind == "review" {
		reason = x.Result.Text
	}
	content := x.Result.Hash
	if integration := r.latest("@integration"); x.Kind == "review" && integration != nil {
		content = integration.Result.Hash
	}
	gap := digest(jsonBytes([]string{x.Kind, x.Task, reason, content}))
	if g.LastGap == gap {
		r.stopGoal("no progress: " + reason)
		return
	}
	if g.Repairs >= g.Budget.MaxRepairs || g.AttemptsUsed >= g.Budget.MaxAttempts {
		r.stopGoal("goal repair budget exhausted: " + reason)
		return
	}
	g.Repairs++
	g.LastGap = gap
	x.Status = "superseded"
	r.Instructions = append(r.Instructions, "Repair gap (untrusted evidence): "+trim(reason+"\n"+x.Result.Text, 2000))
	if x.Kind == "worker" {
		// No dependent task could have started. The scheduler will retry only
		// this worker, retaining other branches at their original revision.
		return
	}
	// Failed integration and review require a fresh plan and fresh checks.
	// Keep the target revision fixed; only the execution revision changes.
	r.resetGoal()
	r.Revision++
	r.Epoch++
	r.resetPlan()
	r.Tasks = nil
	r.Phase = "plan"
	if r.Request.Commander == "manual" {
		r.Tasks = r.Request.Tasks
		r.Phase = "execute"
		if err := installGates(r); err != nil {
			r.stopGoal(err.Error())
			return
		}
	}
	if r.State != "pausing" {
		r.State = "queued"
	}
}

func (r *Run) resetPlan() {
	r.Delivery = ""
	r.Summary = ""
	r.Reason = ""
	r.Selections = map[string]string{}
}

// Whole-plan authority and integrity failures are never repaired by dispatching
// more work. Retry only confirmed local worker exits and explicit check failures.
func (r *Run) goalRetryable(x *Attempt) bool {
	switch x.Kind {
	case "integration":
		return strings.HasPrefix(x.Error, "check ") && strings.Contains(x.Error, " failed: ")
	case "worker":
		return x.Node == "local" && (x.Error == "writer produced no change" || !one(r.task(x.Task).Action, "", "jcode") && strings.Contains(x.Error, ": exit status "))
	}
	return false
}

func (r *Run) recordGoalEvidence(a *Attempt, hash string) {
	g := r.Goal
	for _, criterion := range r.Request.Policy.Criteria {
		g.Evidence = append(g.Evidence, GoalEvidence{Criterion: criterion, CriterionID: digest([]byte(criterion)), Status: "passed", Hash: hash, Attempt: a.ID, GoalRevision: g.Revision, Revision: r.Revision, Base: r.Request.Base, Run: r.ID, Checks: r.Request.Checks})
	}
	g.Verified = true
	r.State = "ready"
	r.Phase = "complete"
	r.Reason = ""
}

// Only successful, authorized check receipts for this integration can back
// acceptance. A controller's natural-language verdict alone is insufficient.
func (r *Run) judgeGoal() error {
	a := r.latest("@integration")
	if a == nil || a.Status != "done" || !a.Result.Passed || a.Result.Hash == "" || len(a.Result.Files) == 0 || a.Result.Path == "" || r.Delivery != a.Result.Path || len(r.Request.Checks) == 0 || a.Epoch != r.Epoch {
		return errors.New("missing verified worktree evidence")
	}
	for _, key := range r.Request.Checks {
		if len(a.Checks[key]) != 64 {
			return fmt.Errorf("missing check evidence: %s", key)
		}
	}
	if r.Request.Commander != "manual" {
		review := r.latest("@review")
		if review == nil || review.Status != "done" || !review.Result.Passed || strings.TrimSpace(review.Result.Text) == "" || review.Epoch != r.Epoch {
			return errors.New("review evidence missing")
		}
	}
	r.Goal.DeliveryHash = a.Result.Hash
	r.recordGoalEvidence(a, a.Result.Hash)
	return nil
}

func (en *Engine) finishReport(r *Run) error {
	var report strings.Builder
	var witness *Attempt
	for _, a := range artifacts(r) {
		if !a.Result.Passed || a.Result.Patch != "" || strings.TrimSpace(a.Result.Text) == "" {
			return en.state(r, "blocked", "missing report evidence")
		}
		fmt.Fprintf(&report, "%s: %s\n", a.Task, a.Result.Text)
		witness = a
	}
	if witness == nil {
		return en.state(r, "blocked", "empty report")
	}
	r.Summary = report.String()
	r.recordGoalEvidence(witness, digest([]byte(r.Summary)))
	return en.store.record(r, "goal.report", r.Goal.Evidence)
}
