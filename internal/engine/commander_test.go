package engine

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestCommanderSnapshotOmitsExecutionPayloads(t *testing.T) {
	run := &Run{ID: "run", Attempts: []*Attempt{{
		ID: "attempt", Task: "task", Kind: "worker", Status: "done",
		Outputs: map[string]string{"suite": strings.Repeat("o", 1000)},
		Checks:  map[string]string{"suite": strings.Repeat("c", 1000)},
		Result: Result{
			Patch:  strings.Repeat("p", 100000),
			Plan:   []Task{{ID: "old", Goal: "old"}},
			Routes: []Route{{Model: strings.Repeat("r", 1000)}},
			SharedTrace: &SharedTrace{
				Archive: strings.Repeat("a", 100000),
			},
			Checkpoint: strings.Repeat("k", 1000),
			Path:       "/private/delivery",
			Engine:     "private-engine",
			Session:    "private-session",
			Text:       "repair evidence",
			Hash:       strings.Repeat("h", 64),
		},
	}}}

	snapshot := commanderSnapshot(run)
	if snapshot == run || snapshot.Attempts[0] == run.Attempts[0] {
		t.Fatal("snapshot aliases the run")
	}
	result := snapshot.Attempts[0].Result
	if result.Patch != "" || result.Plan != nil || result.Routes != nil || result.SharedTrace != nil || result.Checkpoint != "" || result.Path != "" || result.Engine != "" || result.Session != "" {
		t.Fatal("execution payload leaked into commander snapshot")
	}
	if result.Text != "repair evidence" || result.Hash == "" || snapshot.Attempts[0].Task != "task" {
		t.Fatal("controller evidence was dropped")
	}
	if snapshot.Attempts[0].Outputs != nil || snapshot.Attempts[0].Checks != nil {
		t.Fatal("check payload leaked into commander snapshot")
	}
	if len(jsonBytes(snapshot)) >= len(jsonBytes(run))/2 {
		t.Fatal("snapshot did not materially reduce historical payload")
	}
}

func TestCommanderSnapshotLongRepairHistory(t *testing.T) {
	r := &Run{ID: "current", Revision: 121, Goal: &GoalState{Revision: 1, Repairs: 120}, Instructions: []string{"repair newest failure"}}
	for i := 1; i < r.Revision; i++ {
		id := fmt.Sprint(i)
		r.Attempts = append(r.Attempts, &Attempt{ID: id, Revision: i, Status: "superseded", Result: Result{Text: strings.Repeat("stale", 600)}})
		r.Goal.History = append(r.Goal.History, GoalRevision{Revision: i, Run: r.ID})
		r.Goal.RepairLog = append(r.Goal.RepairLog, GoalRepair{Revision: i, Run: r.ID, GoalRevision: 1, Attempt: id, Tests: &TestProgress{Failed: make([]int, 2000)}})
		r.Goal.Decisions = append(r.Goal.Decisions, GoalDecision{Revision: i, Status: "superseded"})
	}
	r.Goal.Decisions = append(r.Goal.Decisions, GoalDecision{Revision: r.Revision, Status: "approved"})
	r.Attempts = append(r.Attempts,
		&Attempt{ID: "source", Revision: 51, Kind: "worker", Status: "done", Result: Result{JcodeWriteCalls: 1}},
		&Attempt{ID: "link", Revision: 52, Kind: "reuse", Status: "done", ReusedFrom: "source"},
		&Attempt{ID: "reuse", Revision: r.Revision, Kind: "reuse", Status: "done", ReusedFrom: "link"},
		&Attempt{ID: "check", Revision: r.Revision, Kind: "integration", Status: "done", Checks: map[string]string{"suite": "receipt"}},
		&Attempt{ID: "review", Revision: r.Revision, Kind: "review", Status: "running"})
	before := jsonBytes(r)
	s := commanderSnapshot(r)
	payload := jsonBytes(s)
	t.Logf("full=%d snapshot=%d", len(before), len(payload))
	if len(payload) >= 300000 || bytes.Contains(payload, []byte("stale")) || !bytes.Equal(before, jsonBytes(r)) {
		t.Fatal("historical payload reached the controller or audit data changed")
	}
	if len(s.Attempts) != 5 || s.Attempts[0].Result.JcodeWriteCalls != 1 || s.Attempts[1].ReusedFrom != "source" || s.Attempts[2].ReusedFrom != "link" || s.Attempts[3].Checks["suite"] != "receipt" || s.Attempts[4].ID != "review" {
		t.Fatal("current evidence or reuse provenance missing")
	}
	if s.Goal.Repairs != 120 || len(s.Goal.Decisions) != 1 || s.Goal.Decisions[0].Status != "approved" || s.Instructions[0] != "repair newest failure" {
		t.Fatal("lost current scope, decision or feedback")
	}
}

func TestCommanderReplanPreservesLastPlanOnlyForSameGoal(t *testing.T) {
	plan := []Task{{ID: "unchanged", Goal: "retain writer"}}
	r := &Run{ID: "run", Revision: 3, Phase: "plan", Goal: &GoalState{Revision: 2}, Attempts: []*Attempt{
		{Revision: 2, Task: "@plan", Kind: "plan", Status: "done", Result: Result{Passed: true, Plan: plan}},
		{Revision: 3, Task: "@plan", Kind: "plan", Status: "running"},
	}}
	r.Goal.History = []GoalRevision{{Run: r.ID, GoalRevision: 2, Revision: 2, Cause: "review_rejected", PlanHash: digest(jsonBytes(plan))}}
	if s := commanderSnapshot(r); len(s.Attempts) != 2 || len(s.Attempts[0].Result.Plan) != 1 || s.Attempts[0].Result.Plan[0].ID != "unchanged" {
		t.Fatal("lost previous plan for selective repair")
	}
	r.Goal.Revision++
	if s := commanderSnapshot(r); len(s.Attempts) != 1 || s.Attempts[0].Revision != 3 {
		t.Fatal("previous goal supplied a stale plan")
	}
}
