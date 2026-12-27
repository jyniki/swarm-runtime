package lifecycle

import (
	"math"
	"slices"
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

func (current *TestProgress) improves(best *TestProgress) bool {
	if current == nil || len(current.Failed) == 0 {
		return false
	}
	if best == nil {
		return true
	}
	if current.Suite != best.Suite || current.Total != best.Total || len(current.Failed) >= len(best.Failed) {
		return false
	}
	for _, id := range current.Failed {
		if _, found := slices.BinarySearch(best.Failed, id); !found {
			return false
		}
	}
	return true
}

type GoalRepair struct {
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

func (g *GoalState) RepairAction(key, kind string, minimumAttempts, passedChecks int, tests *TestProgress) string {
	var suite *TestProgress
	best, stalled := -1, 0
	for _, previous := range g.RepairLog {
		if previous.GoalRevision != g.Revision {
			continue
		}
		if previous.Key == key {
			return "stop_no_progress"
		}
		if previous.Action == "replan" {
			if previous.PassedChecks > best || previous.PassedChecks == best && previous.Tests.improves(suite) {
				best, suite, stalled = previous.PassedChecks, previous.Tests, 0
			} else {
				stalled++
			}
		}
	}
	if kind != "worker" && stalled >= 1 && (passedChecks < best || passedChecks == best && !tests.improves(suite)) {
		return "stop_no_progress"
	}
	if !Allows(g.Budget.MaxRepairs, g.Repairs, 1) || !Allows(g.Budget.MaxAttempts, g.AttemptsUsed, minimumAttempts) {
		return "stop_budget"
	}
	if kind == "worker" {
		return "retry_worker"
	}
	return "replan"
}
