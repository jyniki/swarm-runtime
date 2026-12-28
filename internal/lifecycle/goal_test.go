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

func TestExplicitRepairAndAttemptLimits(t *testing.T) {
	g := GoalState{Budget: GoalBudget{MaxRepairs: 1, MaxAttempts: 3}}
	if g.RepairAction("worker", 2) != "retry_worker" || g.RepairAction("integration", 3) != "replan" {
		t.Fatal("blocked affordable repair")
	}
	if g.RepairAction("review", 4) != "stop_budget" {
		t.Fatal("started a replan without enough attempts")
	}
	g.Repairs = 1
	if g.RepairAction("worker", 2) != "stop_budget" {
		t.Fatal("repair limit ignored")
	}
}
