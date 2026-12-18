package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"swarm/internal/plan"
)

// GoalPolicy is the immutable grant for a goal. Autonomy never widens it.
// Scope is an optional additional restriction inside the granted project.
type GoalPolicy struct {
	GoalID          string              `json:"goal_id,omitempty"`
	Autonomy        string              `json:"autonomy,omitempty"`
	Quality         string              `json:"quality,omitempty"`
	Scope           []string            `json:"scope,omitempty"`
	Protected       []string            `json:"protected,omitempty"`
	Criteria        []string            `json:"criteria,omitempty"`
	CriterionChecks map[string][]string `json:"criterion_checks,omitempty"`
	Milestones      []string            `json:"milestones,omitempty"`
	Budget          GoalBudget          `json:"budget"`
}

type GoalBudget struct {
	MaxAttempts int      `json:"max_attempts,omitempty"`
	MaxSeconds  int      `json:"max_seconds,omitempty"`
	MaxRepairs  int      `json:"max_repairs,omitempty"`
	MaxRequests int      `json:"max_requests,omitempty"`
	MaxUSD      *float64 `json:"max_usd,omitempty"`
}

type GoalState struct {
	History       []GoalRevision    `json:"revisions,omitempty"`
	RepairLog     []GoalRepair      `json:"repairs_log,omitempty"`
	ID            string            `json:"id"`
	Revision      int               `json:"revision"`
	Autonomy      string            `json:"autonomy"`
	Quality       string            `json:"quality"`
	Endpoint      string            `json:"endpoint"`
	Decisions     []GoalDecision    `json:"decisions"`
	Evidence      []GoalEvidence    `json:"evidence"`
	Repairs       int               `json:"repairs"`
	Budget        GoalBudget        `json:"budget"`
	AttemptsUsed  int               `json:"attempts_used"`
	PriorRequests int               `json:"prior_requests"`
	DeliveryHash  string            `json:"delivery_hash"`
	Verified      bool              `json:"verified"`
	Accepted      bool              `json:"accepted"`
	LastGap       string            `json:"last_gap,omitempty"`
	CheckManifest map[string]string `json:"check_manifest,omitempty"`
}

type GoalDecision struct {
	Binding  string `json:"binding"`
	Resolved string `json:"resolved,omitempty"`
	ID       string `json:"id"`
	Task     string `json:"task"`
	Reason   string `json:"reason"`
	Status   string `json:"status"`
	Expires  string `json:"expires"`
	Revision int    `json:"revision"`
}

type GoalEvidence struct {
	Criterion    string            `json:"criterion"`
	CriterionID  string            `json:"criterion_id"`
	Status       string            `json:"status"`
	Hash         string            `json:"hash"`
	Attempt      string            `json:"attempt"`
	GoalRevision int               `json:"goal_revision"`
	Revision     int               `json:"revision"`
	Base         string            `json:"base"`
	Run          string            `json:"run"`
	Checks       []string          `json:"checks"`
	Review       string            `json:"review,omitempty"`
	Receipts     map[string]string `json:"receipts,omitempty"`
}

func initGoal(r *Run, c Config) error {
	q := &r.Request
	if q.Policy == nil {
		return nil
	}
	p := *q.Policy
	q.Policy = &p
	if p.GoalID == "" {
		p.GoalID = uid()
	}
	if p.Autonomy == "" {
		p.Autonomy = "L3"
	}
	if p.Quality == "" {
		p.Quality = "strict"
	}
	if !safeID.MatchString(p.GoalID) || !one(p.Autonomy, "L0", "L1", "L2", "L3", "L4") || p.Quality != "strict" || !one(q.Commander, "codex", "manual") || strings.TrimSpace(q.Goal) == "" {
		return errors.New("invalid goal id, policy, commander or objective")
	}
	for _, paths := range [][]string{p.Scope, p.Protected} {
		for _, path := range paths {
			if !plan.ValidPath(path) {
				return errors.New("invalid goal scope")
			}
		}
	}
	if len(p.Milestones) > 0 && p.Autonomy != "L2" {
		return errors.New("milestones require L2")
	}
	for _, task := range p.Milestones {
		if !safeID.MatchString(task) && !one(task, "@plan", "@integration") {
			return errors.New("invalid milestone task")
		}
	}
	b := &p.Budget
	if b.MaxAttempts == 0 {
		b.MaxAttempts = c.MaxAttempts
	}
	if b.MaxSeconds == 0 {
		b.MaxSeconds = c.MaxSeconds
	}
	if b.MaxRequests == 0 {
		b.MaxRequests = c.MaxRequests
	}
	if b.MaxRepairs == 0 {
		b.MaxRepairs = min(c.MaxAttempts, 2)
	}
	if b.MaxAttempts < 1 || b.MaxAttempts > c.MaxAttempts || b.MaxSeconds < 1 || b.MaxSeconds > c.MaxSeconds || b.MaxRequests < 1 || b.MaxRequests > c.MaxRequests || b.MaxRepairs < 0 || b.MaxRepairs > c.MaxAttempts || b.MaxUSD != nil && *b.MaxUSD < 0 {
		return errors.New("invalid or excessive goal budget")
	}
	if len(p.Criteria) == 0 {
		p.Criteria = []string{q.Acceptance}
		if strings.TrimSpace(q.Acceptance) == "" {
			p.Criteria[0] = q.Goal
		}
	}
	if len(p.Criteria) > 16 {
		return errors.New("too many goal criteria")
	}
	for i, criterion := range p.Criteria {
		if strings.TrimSpace(criterion) == "" || slices.Contains(p.Criteria[:i], criterion) {
			return errors.New("empty or duplicate goal criterion")
		}
	}
	endpoint := "worktree"
	if p.Autonomy == "L0" {
		endpoint = "report"
	} else if len(q.Checks) == 0 {
		return errors.New("strict worktree goal requires registered checks")
	}
	r.Deadline = time.Now().Unix() + int64(b.MaxSeconds)
	r.Goal = &GoalState{ID: p.GoalID, Revision: 1, Autonomy: p.Autonomy, Quality: p.Quality, Endpoint: endpoint, Budget: *b, Decisions: []GoalDecision{}, Evidence: []GoalEvidence{}}
	if endpoint == "worktree" {
		if err := r.pinChecks(c); err != nil {
			return err
		}
	} else if len(p.CriterionChecks) > 0 || len(p.Criteria) > 1 {
		return errors.New("report endpoint requires one report criterion and no code verification bindings")
	}
	if len(r.Tasks) > 0 {
		return installGates(r)
	}
	return nil
}

// Validate the complete plan before dispatching any work. A gate can only
// narrow authority. A broader write root containing a protected child is denied.
func installGates(r *Run) error {
	p := r.Request.Policy
	protected := lowerPaths(p.Protected)
	for _, t := range r.Tasks {
		if p.Autonomy == "L0" && len(t.Write) > 0 {
			return errors.New("L0 is read-only")
		}
		for _, path := range t.Write {
			if len(p.Scope) > 0 && !plan.Within(path, p.Scope) || plan.Overlap([]string{strings.ToLower(path)}, protected) {
				return fmt.Errorf("task %s outside goal grant", t.ID)
			}
		}
	}
	switch p.Autonomy {
	case "L1":
		r.gate("@plan", "Confirm this execution plan")
	case "L2":
		for i, task := range p.Milestones {
			if (!one(task, "@plan", "@integration") && r.task(task).ID == "") || slices.Contains(p.Milestones[:i], task) {
				return errors.New("missing or duplicate milestone task")
			}
			if task == "@plan" {
				r.gate(task, "Confirm this execution plan")
			}
		}
	}
	return nil
}

func lowerPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = strings.ToLower(p)
	}
	return out
}

func (r *Run) gate(task, reason string) {
	expires := minTime(time.Unix(r.Deadline, 0), time.Now().Add(time.Hour))
	r.Goal.Decisions = append(r.Goal.Decisions, GoalDecision{ID: uid(), Task: task, Binding: r.decisionBinding(task), Reason: reason, Status: "pending", Revision: r.Revision, Expires: expires.UTC().Format(time.RFC3339Nano)})
}

func (r *Run) gated(task string) bool {
	if r.Goal == nil {
		return false
	}
	for _, d := range r.Goal.Decisions {
		if d.Revision == r.Revision && d.Task == task {
			return d.Status != "approved" || d.Binding != r.decisionBinding(task)
		}
	}
	return false
}

func (r *Run) decide(cmd Command) error {
	if r.Goal == nil || !one(cmd.Value, "approve", "reject") || !one(r.State, "queued", "running", "waiting") {
		return errors.New("invalid decision")
	}
	for i := range r.Goal.Decisions {
		d := &r.Goal.Decisions[i]
		if d.ID != cmd.Task || d.Status != "pending" || d.Revision != r.Revision {
			continue
		}
		expiry, err := time.Parse(time.RFC3339Nano, d.Expires)
		if err != nil || !time.Now().Before(expiry) {
			return errors.New("expired decision")
		}
		if d.Binding != r.decisionBinding(d.Task) {
			return errors.New("decision inputs changed")
		}
		d.Resolved = now()
		d.Status = "approved"
		if cmd.Value == "reject" {
			d.Status = "rejected"
		}
		if r.State == "waiting" {
			r.State = "queued"
			r.Reason = ""
		}
		return nil
	}
	return errors.New("unknown or closed decision")
}

// A milestone is only actionable once its inputs exist. The approval binds
// the exact dependency receipts (or all selected outputs for integration).
func (r *Run) decisionBinding(task string) string {
	var inputs []string
	for _, a := range artifacts(r) {
		if task == "@integration" || slices.Contains(r.task(task).Depends, a.Task) {
			inputs = append(inputs, a.ID, a.Result.Hash, digest([]byte(a.Result.Text)))
		}
	}
	return digest(jsonBytes([]any{r.ID, r.Goal.Revision, r.Epoch, r.Revision, r.Request.Base, r.Goal.CheckManifest, r.Tasks, task, inputs}))
}

func (en *Engine) milestone(r *Run, task string) (bool, error) {
	if r.Goal == nil || r.Goal.Autonomy != "L2" {
		return false, nil
	}
	keys := r.Request.Policy.Milestones
	if !slices.Contains(keys, task) && !(task == "@integration" && len(keys) == 0) {
		return false, nil
	}
	for _, d := range r.Goal.Decisions {
		if d.Revision != r.Revision || d.Task != task {
			continue
		}
		if d.Status == "approved" && d.Binding != r.decisionBinding(task) {
			return true, errors.New("approved milestone inputs changed")
		}
		return d.Status != "approved", nil
	}
	reason := "Confirm task milestone: " + task
	if task == "@integration" {
		reason = "Confirm integration milestone"
	}
	r.gate(task, reason)
	return true, en.store.record(r, "decision.required", r.Goal.Decisions[len(r.Goal.Decisions)-1])
}
