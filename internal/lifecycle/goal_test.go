package lifecycle

import (
	"testing"
	"time"
)

func TestGoalDecisionExpiryAndRevision(t *testing.T) {
	at := time.Unix(2000, 0).UTC()
	g := GoalState{Verified: true, Accepted: true, DeliveryHash: "old", Decisions: []GoalDecision{
		{Status: "pending", Expires: at.Format(time.RFC3339Nano)},
		{Status: "pending", Expires: at.Add(time.Second).Format(time.RFC3339Nano)},
		{Status: "approved"},
		{Status: "pending", Expires: "invalid"},
	}}
	if !g.Expire(at) || g.Expire(at) || g.Decisions[0].Status != "expired" || g.Decisions[3].Status != "expired" || g.Decisions[1].Status != "pending" {
		t.Fatal(g.Decisions)
	}
	g.Reset(at)
	if g.Accepted || g.Verified || g.DeliveryHash != "" || g.Evidence == nil || g.Decisions[1].Status != "superseded" || g.Decisions[2].Status != "approved" {
		t.Fatal(g)
	}
}
func TestRepairScopeAndLimits(t *testing.T) {
	g := GoalState{Revision: 2, Budget: GoalBudget{MaxRepairs: 1, MaxAttempts: 3}, RepairLog: []GoalRepair{{GoalRevision: 1, Key: "gap"}}}
	if g.RepairAction("gap", "worker", 2, 0, nil) != "retry_worker" || g.RepairAction("gap", "integration", 3, 0, nil) != "replan" {
		t.Fatal("prior target prevented repair")
	}
	g.Repairs = 1
	if g.RepairAction("gap", "worker", 2, 0, nil) != "stop_budget" {
		t.Fatal("budget ignored")
	}
	g.RepairLog = append(g.RepairLog, GoalRepair{GoalRevision: 2, Key: "gap"})
	if g.RepairAction("gap", "review", 4, 0, nil) != "stop_no_progress" {
		t.Fatal("gap repeated")
	}
}

func TestRepairRequiresNewHighAfterTwoStalledPlans(t *testing.T) {
	g := GoalState{Revision: 2, AttemptsUsed: 68, Repairs: 7, RepairLog: []GoalRepair{
		{GoalRevision: 1, Action: "replan", PassedChecks: 7},
		{GoalRevision: 2, Action: "replan", PassedChecks: 3},
		{GoalRevision: 2, Action: "retry_worker"},
		{GoalRevision: 2, Action: "replan", PassedChecks: 2},
	}}
	if g.RepairAction("new", "integration", 4, 3, nil) != "stop_no_progress" || g.RepairAction("better", "review", 4, 4, nil) != "replan" {
		t.Fatal("regression mistaken for forward progress or new high ignored")
	}
	if g.RepairAction("independent", "worker", 3, 0, nil) != "retry_worker" {
		t.Fatal("independent worker lost its retry")
	}
}

func TestTestProgressRequiresStrictSubsetOfBestRound(t *testing.T) {
	best := &TestProgress{Suite: "inventory", Total: 6, Failed: []int{0, 1, 2}}
	g := GoalState{Revision: 1, RepairLog: []GoalRepair{
		{GoalRevision: 1, Action: "replan", PassedChecks: 1, Tests: best},
		{GoalRevision: 1, Action: "replan", PassedChecks: 1, Tests: &TestProgress{Suite: "inventory", Total: 6, Failed: []int{0, 1, 2, 3}}},
	}}
	for _, tests := range []*TestProgress{nil, best, {Suite: "changed", Total: 6, Failed: []int{1}},
		{Suite: "inventory", Total: 6, Failed: []int{0, 3}}, {Suite: "inventory", Total: 5, Failed: []int{1}}} {
		if g.RepairAction("different", "integration", 1, 1, tests) != "stop_no_progress" {
			t.Fatal("credited regression or changed suite", tests)
		}
	}
	improved := &TestProgress{Suite: "inventory", Total: 6, Failed: []int{0, 2}}
	if g.RepairAction("different", "integration", 1, 1, improved) != "replan" {
		t.Fatal("ignored passing test")
	}
	g.Budget.MaxRepairs, g.Repairs = 2, 2
	if g.RepairAction("different", "integration", 1, 1, improved) != "stop_budget" {
		t.Fatal("test progress overrode explicit limit")
	}
}

func TestFirstCompletedSuiteAfterBuildFailureSetsBaselineOnce(t *testing.T) {
	g := GoalState{Revision: 1, RepairLog: []GoalRepair{{Key: "build", GoalRevision: 1, Action: "replan"}}}
	first := &TestProgress{Suite: "original", Total: 4, Failed: []int{0, 1, 2}}
	g.RepairLog = append(g.RepairLog, GoalRepair{Key: "first", GoalRevision: 1, Action: "replan", Tests: first})
	if g.RepairAction("second", "integration", 1, 0, &TestProgress{Suite: "original", Total: 4, Failed: []int{0, 2}}) != "replan" {
		t.Fatal("build error prevented tracking a completed suite")
	}
	g.RepairLog = append(g.RepairLog, GoalRepair{Key: "reset", GoalRevision: 1, Action: "replan", Tests: &TestProgress{Suite: "other", Total: 3, Failed: []int{1}}})
	if g.RepairAction("third", "integration", 1, 0, &TestProgress{Suite: "another", Total: 3, Failed: []int{1}}) != "stop_no_progress" {
		t.Fatal("changing inventory restarted progress tracking")
	}
}
