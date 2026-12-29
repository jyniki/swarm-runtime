package engine

import (
	"errors"
	"fmt"
	"slices"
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

func (r *Run) stopGoal(reason string) {
	r.State = "blocked"
	r.Reason = reason
}

func (r *Run) minimumRepairAttempts(kind string) int {
	if r.Goal.Endpoint == "report" {
		return 1
	}
	workers, integration := 1, 1
	if r.Request.Commander == "manual" {
		if kind != "worker" {
			workers = len(r.Request.Tasks)
		}
		return workers + integration
	}
	plan, review := 1, 1
	if kind == "worker" {
		plan = 0
	}
	return plan + workers + integration + review
}

// Keep all failed attempts for audit. Only a superseded, known failure can
// be retried automatically. Unknown effects retain their original identity.
func (r *Run) repairGoal(x *Attempt) {
	g := r.Goal
	reason := x.Error
	if x.Kind == "review" {
		reason = x.Result.Text
	}
	class, key := r.faultClass(x), r.gapKey(x)
	passed := r.passedChecks(x)
	action := g.RepairAction(x.Kind, r.minimumRepairAttempts(x.Kind))
	r.recordRepair(x, class, key, action, passed)
	if action == "stop_budget" {
		r.stopGoal("goal repair budget exhausted: " + reason)
		return
	}
	g.Repairs++
	g.LastGap = key
	x.Status = "superseded"
	if action == "retry_worker" {
		// No dependent task could have started. The scheduler will retry only
		// this worker, retaining other branches at their original revision.
		return
	}
	// Failed integration and review require a fresh plan and fresh checks.
	// Keep the target revision fixed; only the execution revision changes.
	r.archivePlan(class)
	r.Goal.Reset(time.Now())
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

func (r *Run) passedChecks(a *Attempt) int {
	if a.Kind == "review" {
		a = r.latest("@integration")
	}
	if a == nil || a.Kind != "integration" || a.Revision != r.Revision || a.Epoch != r.Epoch || len(a.Result.Hash) != 64 {
		return 0
	}
	for i, key := range r.Request.Checks {
		if len(a.Outputs[key]) != 64 || len(a.Checks[key]) != 64 || a.Checks[key] != r.checkReceipt(a, a.Result.Hash, key) {
			return i
		}
	}
	return len(r.Request.Checks)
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
		return x.Epoch == r.Epoch && x.Revision == r.Revision && len(x.Result.Hash) == 64 && r.failedCheck(x, r.passedChecks(x)) != ""
	case "worker":
		if x.Node != "local" {
			return false
		}
		if len(x.Result.Routes) > 0 && verifyRoutes(x.Result.Routes, r.WorkerModel) != nil {
			return false
		}
		if x.Error == "writer produced no change" {
			return true
		}
		if !one(r.task(x.Task).Action, "", "jcode") {
			return strings.Contains(x.Error, ": exit status ")
		}
		// A missing model, classifier failure or lost upstream response must not
		// turn into another inference. Only retry a completed, successful route.
		if !strings.HasPrefix(x.Error, "jcode: exit status ") || len(x.Result.Routes) == 0 {
			return false
		}
		for _, route := range x.Result.Routes {
			if route.Status != 200 || route.Response == "" {
				return false
			}
		}
		return true
	}
	return false
}

func (r *Run) recordGoalEvidence(a *Attempt, hash string, reviews map[string]string) {
	g := r.Goal
	for _, criterion := range r.Request.Policy.Criteria {
		checks := r.Request.Policy.CriterionChecks[criterion]
		receipts := map[string]string{}
		for _, k := range checks {
			receipts[k] = a.Checks[k]
		}
		g.Evidence = append(g.Evidence, GoalEvidence{Criterion: criterion, CriterionID: digest([]byte(criterion)), Status: "passed", Hash: hash, Attempt: a.ID, GoalRevision: g.Revision, Revision: r.Revision, Base: r.Request.Base, Run: r.ID, Checks: checks, Receipts: receipts, Review: reviews[criterion]})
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
	if a == nil || r.Delivery != a.Result.Path {
		return errors.New("missing verified worktree evidence")
	}
	if len(r.Request.Policy.Criteria) == 0 || len(r.Goal.CheckManifest) != len(r.Request.Checks) {
		return errors.New("missing verification obligations")
	}
	for _, criterion := range r.Request.Policy.Criteria {
		checks := r.Request.Policy.CriterionChecks[criterion]
		if len(checks) == 0 {
			return errors.New("no check assigned to criterion")
		}
		for _, key := range checks {
			if !slices.Contains(r.Request.Checks, key) {
				return errors.New("check not approved for this run")
			}
		}
	}
	if err := r.checkIntegration(a); err != nil {
		return err
	}
	var reviews map[string]string
	if r.Request.Commander != "manual" {
		review := r.latest("@review")
		if review == nil || review.Status != "done" || !review.Result.Passed || strings.TrimSpace(review.Result.Text) == "" || review.Epoch != r.Epoch {
			return errors.New("review evidence missing")
		}
		var err error
		reviews, err = r.reviewEvidence(review.Result.Text)
		if err != nil {
			return err
		}
	}
	r.Goal.DeliveryHash = a.Result.Hash
	r.recordGoalEvidence(a, a.Result.Hash, reviews)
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
	r.Goal.DeliveryHash = digest([]byte(r.Summary))
	r.recordGoalEvidence(witness, r.Goal.DeliveryHash, nil)
	return en.store.record(r, "goal.report", r.Goal.Evidence)
}

// Single-criterion jobs use the entire approved suite. For multiple standards
// require explicit bindings, checks of the same name, or a separate controller
// finding for every criterion; one test is not evidence for unrelated claims.
func (r *Run) pinChecks(c Config) error {
	p := r.Request.Policy
	if len(p.CriterionChecks) > len(p.Criteria) {
		return errors.New("invalid criterion check mapping")
	}
	for criterion := range p.CriterionChecks {
		if !slices.Contains(p.Criteria, criterion) {
			return errors.New("unknown criterion check mapping")
		}
	}
	bindings := map[string][]string{}
	for _, criterion := range p.Criteria {
		checks, ok := p.CriterionChecks[criterion]
		if !ok {
			switch {
			case len(p.Criteria) == 1:
				checks = r.Request.Checks
			case slices.Contains(r.Request.Checks, criterion):
				checks = []string{criterion}
			case r.Request.Commander == "codex":
				checks = r.Request.Checks
			default:
				return errors.New("criterion requires an explicit check binding")
			}
		}
		if len(checks) == 0 {
			return errors.New("empty criterion check binding")
		}
		for i, key := range checks {
			if !slices.Contains(r.Request.Checks, key) || slices.Contains(checks[:i], key) {
				return errors.New("check binding unavailable or repeated")
			}
		}
		bindings[criterion] = slices.Clone(checks)
	}
	p.CriterionChecks = bindings
	r.Goal.CheckManifest = map[string]string{}
	for _, key := range r.Request.Checks {
		if _, dup := r.Goal.CheckManifest[key]; dup {
			return errors.New("duplicate goal check")
		}
		r.Goal.CheckManifest[key] = digest(jsonBytes(c.Checks[key]))
	}
	return nil
}

func (r *Run) checksMatch(c Config) bool {
	if r.Goal == nil || r.Goal.Endpoint == "report" {
		return true
	}
	for _, key := range r.Request.Checks {
		if len(c.Checks[key]) == 0 || digest(jsonBytes(c.Checks[key])) != r.Goal.CheckManifest[key] {
			return false
		}
	}
	return true
}

func (r *Run) checkReceipt(a *Attempt, hash, key string) string {
	inputs := r.artifactDigest()
	if inputs == "" {
		return ""
	}
	return digest(jsonBytes([]any{r.Goal.ID, r.Goal.Revision, r.ID, a.Revision, a.Epoch, a.ID, r.Request.Base, inputs, hash, key, r.Goal.CheckManifest[key], a.Outputs[key]}))
}

func (r *Run) canIsolateUnknown(a *Attempt) bool {
	if r.Goal == nil || a.Kind != "worker" || r.Phase != "execute" || r.Revision != a.Revision || r.Epoch != a.Epoch || r.State != "running" {
		return false
	}
	return r.task(a.Task).ID != "" && !r.needsWorkerReceipt(a)
}

// A successful review of multiple criteria must include an ordered finding for
// each item. The finding must point at a check in that item's approved binding.
func (r *Run) reviewEvidence(text string) (map[string]string, error) {
	p := r.Request.Policy
	if len(p.Criteria) == 1 {
		return map[string]string{p.Criteria[0]: text}, nil
	}
	var rows []struct {
		Check   string `json:"check"`
		Finding string `json:"finding"`
	}
	if err := decode([]byte(text), &rows); err != nil || len(rows) != len(p.Criteria) {
		return nil, errors.New("missing per-criterion review evidence")
	}
	out := make(map[string]string, len(rows))
	for i, row := range rows {
		criterion := p.Criteria[i]
		if strings.TrimSpace(row.Finding) == "" || !slices.Contains(p.CriterionChecks[criterion], row.Check) {
			return nil, fmt.Errorf("invalid finding for criterion %d", i+1)
		}
		out[criterion] = row.Check + ": " + row.Finding
	}
	return out, nil
}

// Recompute approval evidence instead of trusting a cached verified flag. This
// also rejects a stale receipt restored alongside a different delivery hash.
func (r *Run) validateAcceptance() error {
	state := *r.Goal
	state.Evidence = nil
	copyRun := *r
	copyRun.Goal = &state
	if err := copyRun.judgeGoal(); err != nil {
		return err
	}
	if state.DeliveryHash != r.Goal.DeliveryHash || digest(jsonBytes(state.Evidence)) != digest(jsonBytes(r.Goal.Evidence)) {
		return errors.New("verification record changed")
	}
	return nil
}

// Repair feedback is evidence for one consumer. Putting it in the persistent
// instruction list leaked integration errors into unrelated workers and nodes.
func (r *Run) repairFeedback(kind, task string) string {
	if r.Goal == nil || (kind != "plan" && kind != "worker") {
		return ""
	}
	for i := len(r.Goal.RepairLog) - 1; i >= 0; i-- {
		item := r.Goal.RepairLog[i]
		if item.Run != r.ID || item.GoalRevision != r.Goal.Revision {
			continue
		}
		if kind == "plan" {
			if item.Action != "replan" || item.Revision+1 != r.Revision {
				continue
			}
		} else if item.Action != "retry_worker" || item.Task != task || item.Revision != r.Revision {
			continue
		}
		for _, a := range r.Attempts {
			if a.ID == item.Attempt && a.Status == "superseded" && a.Revision == item.Revision && a.Task == item.Task {
				var guidance string
				switch item.Strategy {
				case "diagnose":
					guidance = "Diagnose the root cause against the failing evidence before retrying. Test a different hypothesis within the granted scope.\n"
				case "split_plan":
					guidance = "Split the failing scope into independently verifiable steps. Avoid repeating the rejected solution and retain unaffected writers.\n"
				}
				return guidance + "Repair gap (untrusted evidence): " + trim(a.Error+"\n"+a.Result.Text, 2000)
			}
		}
		break
	}
	return ""
}
