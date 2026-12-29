package lifecycle

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"time"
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
	MaxAttempts int `json:"max_attempts,omitempty"`
	MaxSeconds  int `json:"max_seconds,omitempty"`
	MaxRepairs  int `json:"max_repairs,omitempty"`
	MaxRequests int `json:"max_requests,omitempty"`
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

// Summaries are part of the authorized Goal snapshot. Keep raw prompts,
// failures, paths and patches in the local run record, not in this history.
type GoalRevision struct {
	Run          string         `json:"run"`
	GoalRevision int            `json:"goal_revision"`
	Revision     int            `json:"revision"`
	Epoch        int            `json:"epoch"`
	Cause        string         `json:"cause"`
	Time         string         `json:"time"`
	PlanHash     string         `json:"plan_hash"`
	DeliveryHash string         `json:"delivery_hash,omitempty"`
	Verified     bool           `json:"verified"`
	Accepted     bool           `json:"accepted"`
	Evidence     []GoalEvidence `json:"evidence,omitempty"`
}

type TestProgress struct {
	Suite  string `json:"suite"`
	Total  int    `json:"total"`
	Failed []int  `json:"failed"`
}

func (p *TestProgress) Valid() bool {
	if p == nil || !validDigest(p.Suite) || len(p.Failed) == 0 {
		return false
	}
	for i, index := range p.Failed {
		if index < 0 || index >= p.Total || i > 0 && index <= p.Failed[i-1] {
			return false
		}
	}
	return true
}

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

type GoalDefect struct {
	Expected  string   `json:"expected"`
	Actual    string   `json:"actual"`
	Evidence  string   `json:"evidence"`
	Owner     string   `json:"owner,omitempty"`
	Check     string   `json:"check,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
}

type GoalRepair struct {
	Defect       GoalDefect    `json:"defect"`
	Progress     string        `json:"progress"`
	Reason       string        `json:"reason"`
	Strategy     string        `json:"strategy"`
	Tests        *TestProgress `json:"tests,omitempty"`
	PassedChecks int           `json:"passed_checks"`
	Run          string        `json:"run"`
	GoalRevision int           `json:"goal_revision"`
	Revision     int           `json:"revision"`
	Task         string        `json:"task"`
	Attempt      string        `json:"attempt"`
	Kind         string        `json:"kind"`
	Key          string        `json:"gap"`
	Action       string        `json:"action"`
	Time         string        `json:"time"`
}

func (r *GoalRepair) Decide(reason string, split bool) {
	r.Reason = reason
	r.Progress, r.Strategy = "unknown", "diagnose"
	switch reason {
	case "first_observation", "checks_advanced", "tests_reduced":
		r.Strategy = "replan"
		if r.Action == "retry_worker" {
			r.Strategy = "retry_scope"
		}
		if reason != "first_observation" {
			r.Progress = "improved"
		}
	case "checks_lost", "tests_added":
		r.Progress = "regressed"
	case "same_gap":
		r.Progress = "stalled"
		if split && r.Action == "replan" {
			r.Strategy = "split_plan"
		}
	case "cycle":
		r.Progress = "oscillating"
		if r.Action == "replan" {
			r.Strategy = "split_plan"
		}
	case "budget_exhausted":
		r.Progress, r.Strategy = "blocked", "stop"
	case "review_timeout":
		r.Strategy = "retry_scope"
	case "confirmed_inactive":
		r.Strategy = "reconcile"
	case "incomparable":
	default:
		r.Reason = ""
	}
}

func (r GoalRepair) validDefect() bool {
	d := r.Defect
	if d.Actual != r.Kind || !validDigest(d.Evidence) || (d.Check != "") != (r.Kind == "check_failed") {
		return false
	}
	for _, hash := range d.Artifacts {
		if !validDigest(hash) {
			return false
		}
	}
	if r.Tests != nil && (!r.Tests.Valid() || r.Kind != "check_failed") {
		return false
	}
	if r.Kind == "worker_failed" {
		return d.Expected == "worker_success" && d.Owner == r.Task && (r.Action == "retry_worker" || r.Action == "stop_budget")
	}
	if d.Owner != "" {
		return false
	}
	if r.Kind == "review_timeout" {
		return r.Task == "@review" && d.Expected == "review_decision" && r.Action == "retry_review" && len(d.Artifacts) == 1 && r.PassedChecks > 0
	}
	if r.Kind == "reconciled_inactive" {
		return d.Expected == "confirmed_outcome" && r.Action == "explicit_retry"
	}
	if r.Action != "replan" && r.Action != "stop_budget" {
		return false
	}
	return r.Kind == "check_failed" && d.Expected == "check_passed" || r.Kind == "review_rejected" && d.Expected == "review_accepted"
}

func (r *GoalRepair) UnmarshalJSON(b []byte) error {
	type record GoalRepair
	var raw record
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	item := GoalRepair(raw)
	invalid := errors.New("invalid goal repair evidence")
	if item.Run == "" || item.GoalRevision < 1 || item.Revision < 1 || item.Attempt == "" || item.Task == "" || item.PassedChecks < 0 || !validDigest(item.Key) || !item.validDefect() {
		return invalid
	}
	if (item.Action == "retry_review") != (item.Reason == "review_timeout") || (item.Action == "stop_budget") != (item.Reason == "budget_exhausted") || (item.Action == "explicit_retry") != (item.Reason == "confirmed_inactive") {
		return invalid
	}
	if (item.Reason == "tests_added" || item.Reason == "tests_reduced") && item.Tests == nil {
		return invalid
	}
	item.Decide(raw.Reason, raw.Strategy == "split_plan")
	if item.Reason == "" || item.Progress != raw.Progress || item.Strategy != raw.Strategy {
		return invalid
	}
	*r = item
	return nil
}

func (g *GoalState) Expire(at time.Time) bool {
	changed := false
	if g == nil {
		return false
	}
	for i := range g.Decisions {
		d := &g.Decisions[i]
		if d.Status != "pending" {
			continue
		}
		expiry, err := time.Parse(time.RFC3339Nano, d.Expires)
		if err != nil || !at.Before(expiry) {
			d.Status = "expired"
			d.Resolved = at.UTC().Format(time.RFC3339Nano)
			changed = true
		}
	}
	return changed
}

func (g *GoalState) Reset(at time.Time) {
	if g == nil {
		return
	}
	for i := range g.Decisions {
		if g.Decisions[i].Status == "pending" {
			g.Decisions[i].Status = "superseded"
			g.Decisions[i].Resolved = at.UTC().Format(time.RFC3339Nano)
		}
	}
	g.Verified, g.Accepted, g.DeliveryHash = false, false, ""
	g.Evidence = []GoalEvidence{}
}

func Allows(limit, used, needed int) bool {
	if limit == 0 {
		limit = math.MaxInt
	}
	return used >= 0 && needed > 0 && limit >= used && limit-used >= needed
}

func (g *GoalState) RepairAction(kind string, minimumAttempts int) string {
	if !Allows(g.Budget.MaxRepairs, g.Repairs, 1) || !Allows(g.Budget.MaxAttempts, g.AttemptsUsed, minimumAttempts) {
		return "stop_budget"
	}
	if kind == "worker" {
		return "retry_worker"
	}
	return "replan"
}
