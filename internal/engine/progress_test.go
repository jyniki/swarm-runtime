package engine

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRepairAdvancesThroughChecks(t *testing.T) {
	c, q := goalDemo(t)
	for _, key := range []string{"parse", "validate", "persist", "reload", "first", "second"} {
		c.Checks[key] = []string{"sh", "-c", `test -f "$1" || { touch "$1"; exit 1; }`, "check", filepath.Join(home(), key)}
		q.Checks = append(q.Checks, key)
	}
	en := start(t, c)
	all := q.Checks
	q.Checks = all[:5]
	r, err := en.create(context.Background(), q, "progress")
	must(t, err)
	r = waitForRevisions(t, en, r.ID, 5, "ready")
	if r.Goal.Repairs != 4 || r.Goal.AttemptsUsed != 15 || !r.Goal.Verified || len(r.Goal.Evidence[0].Receipts) != 5 {
		t.Fatal(r.Goal)
	}
	for i, entry := range r.Goal.RepairLog {
		if entry.PassedChecks != i+1 {
			t.Fatal(entry)
		}
	}
	a := r.latest("@integration")
	a.Checks["parse"] = a.Checks["pair"]
	if r.passedChecks(a) != 1 || r.validateAcceptance() == nil {
		t.Fatal("substituted receipt counted as progress")
	}
	if dirty, err := gStatus(c.Projects["sample"]); err != nil || dirty != "" {
		t.Fatal(dirty, err)
	}
	q.Policy.Budget.MaxRepairs = 1
	q.Checks = all
	r, err = en.create(context.Background(), q, "limited")
	must(t, err)
	r = waitFor(t, en, r.ID, "blocked")
	if r.Goal.Repairs != 1 || r.Goal.RepairLog[1].Action != "stop_budget" || r.Goal.Verified {
		t.Fatal(r.Goal)
	}
}

func TestRepeatedIdenticalFailureEventuallyDelivers(t *testing.T) {
	c, q := goalDemo(t)
	c.Checks["availability"] = []string{"sh", "-c", `echo try >> "$1"; test "$(wc -l < "$1")" -gt 4`, "check", filepath.Join(home(), "tries")}
	q.Checks = append(q.Checks, "availability")
	en := start(t, c)
	r, err := en.create(context.Background(), q, "same-gap")
	must(t, err)
	r = waitForRevisions(t, en, r.ID, 5, "ready")
	g := r.Goal
	if g.Budget != (GoalBudget{}) || g.Repairs != 4 || len(g.RepairLog) != 4 || r.Revision != 5 || !g.Verified || g.Accepted {
		t.Fatal("expected four repairs and one verified delivery", g)
	}
	for _, item := range g.RepairLog {
		if item.Key == "" || item.Key != g.RepairLog[0].Key || item.Action != "replan" || item.PassedChecks != 1 {
			t.Fatal("expected identical gaps with no check progress", item)
		}
	}
	if len(g.Evidence) != 1 || g.Evidence[0].Revision != 5 || g.Evidence[0].Hash != g.DeliveryHash || len(g.Evidence[0].Receipts) != 2 {
		t.Fatal("delivery lacks final revision receipts", g.Evidence)
	}
	must(t, r.validateAcceptance())
}

func TestChangingPatchWithoutCheckProgressHonoursOnlyExplicitLimit(t *testing.T) {
	c, q := goalDemo(t)
	c.Actions["one"] = []string{"sh", "-c", `echo "$PPID-$$" > a`}
	c.Checks["pair"] = []string{"false"}
	q.Policy.Budget.MaxRepairs = 12
	en := start(t, c)
	r, err := en.create(context.Background(), q, "plateau")
	must(t, err)
	r = waitForRevisions(t, en, r.ID, 13, "blocked")
	if r.Goal.Repairs != 12 || len(r.Goal.RepairLog) != 13 || !strings.Contains(r.Reason, "budget exhausted") || r.Goal.Verified || r.Goal.RepairLog[12].Action != "stop_budget" {
		t.Fatal(r.Goal.Repairs, r.Reason, len(r.Goal.RepairLog))
	}
}

func TestGoalOptionalExecutionLimits(t *testing.T) {
	c, q := goalDemo(t)
	q.Policy.Autonomy = "L1"
	r := Run{Request: q, Tasks: q.Tasks}
	must(t, initGoal(&r, c))
	expires, err := time.Parse(time.RFC3339Nano, r.Goal.Decisions[0].Expires)
	must(t, err)
	if r.Goal.Budget != (GoalBudget{}) || r.Deadline != 0 || time.Until(expires) < 59*time.Minute || time.Until(expires) > time.Hour {
		t.Fatal(r.Goal.Budget, r.Deadline, expires)
	}
	q.Policy.Budget = GoalBudget{MaxSeconds: 30, MaxAttempts: 100, MaxRepairs: 50}
	r = Run{Request: q, Tasks: q.Tasks}
	must(t, initGoal(&r, c))
	expires, err = time.Parse(time.RFC3339Nano, r.Goal.Decisions[0].Expires)
	must(t, err)
	if expires.Unix() != r.Deadline || time.Until(expires) > 30*time.Second || time.Until(expires) < 28*time.Second {
		t.Fatal(r.Deadline, expires)
	}
	for _, budget := range []GoalBudget{{MaxSeconds: -1}, {MaxSeconds: math.MaxInt}, {MaxAttempts: -1}, {MaxRepairs: -1}} {
		q.Policy.Budget = budget
		if initGoal(&Run{Request: q}, c) == nil {
			t.Fatal("invalid limit accepted", budget)
		}
	}
}
