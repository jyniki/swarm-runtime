package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGoalRepairDecisionsUseComparableEvidence(t *testing.T) {
	c, q := goalDemo(t)
	c.Checks["suite"] = []string{"go", "test", "-json", "./..."}
	q.Checks = append(q.Checks, "suite")
	r := Run{ID: uid(), Request: q, State: "running", Epoch: 1, Revision: 1, Tasks: q.Tasks}
	must(t, initGoal(&r, c))
	r.Request.Commander = "codex"
	fail := func(check, patch, suite string, failed ...int) GoalRepair {
		t.Helper()
		a := &Attempt{ID: uid(), Task: "@integration", Kind: "integration", Epoch: r.Epoch, Revision: r.Revision, Status: "failed", Error: "check " + check + " failed: exit status 2", Result: Result{Hash: digest([]byte(patch)), Text: "private detail"}}
		if check == "suite" {
			r.Tasks = q.Tasks
			for _, task := range r.Tasks {
				r.Attempts = append(r.Attempts, &Attempt{ID: uid(), Task: task.ID, Kind: "worker", Node: "local", Epoch: r.Epoch, Revision: r.Revision, Status: "done", Result: Result{Passed: true}})
			}
			a.Outputs = map[string]string{"pair": digest([]byte("ok"))}
			a.Checks = map[string]string{"pair": r.checkReceipt(a, a.Result.Hash, "pair")}
			a.Tests = &TestProgress{Suite: digest([]byte(suite)), Total: 4, Failed: failed}
		}
		r.Attempts = append(r.Attempts, a)
		r.repairGoal(a)
		item := r.Goal.RepairLog[len(r.Goal.RepairLog)-1]
		if item.Defect.Check != check || item.Defect.Actual != "check_failed" || item.Defect.Expected != "check_passed" || item.Defect.Owner != "" || len(item.Defect.Artifacts) != 1 || item.Defect.Artifacts[0] != a.Result.Hash {
			t.Fatal("check defect not tied to the failed candidate", item)
		}
		return item
	}
	assert := func(item GoalRepair, progress, reason, strategy string) {
		t.Helper()
		if item.Progress != progress || item.Reason != reason || item.Strategy != strategy {
			t.Fatalf("want %s/%s/%s, got %+v", progress, reason, strategy, item)
		}
	}
	first := fail("pair", "one", "")
	assert(first, "unknown", "first_observation", "replan")
	repeat := fail("pair", "one", "")
	assert(repeat, "stalled", "same_gap", "diagnose")
	if first.Defect.Evidence == repeat.Defect.Evidence || !strings.Contains(r.repairFeedback("plan", "@plan"), "Diagnose") {
		t.Fatal("repeat did not bind fresh evidence and change feedback")
	}
	assert(fail("pair", "one", ""), "stalled", "same_gap", "split_plan")
	assert(fail("suite", "two", "suite", 1, 2), "improved", "checks_advanced", "replan")
	assert(fail("suite", "three", "suite", 2), "improved", "tests_reduced", "replan")
	assert(fail("suite", "four", "suite", 2, 3), "regressed", "tests_added", "diagnose")
	assert(fail("suite", "five", "suite", 1), "unknown", "incomparable", "diagnose")
	assert(fail("suite", "six", "different", 1), "unknown", "incomparable", "diagnose")
	assert(fail("pair", "seven", ""), "regressed", "checks_lost", "diagnose")
	r.Goal.Revision++
	assert(fail("pair", "seven", ""), "unknown", "first_observation", "replan")
	r.ID = uid()
	assert(fail("pair", "seven", ""), "unknown", "first_observation", "replan")
	r.Goal.Budget.MaxRepairs = r.Goal.Repairs
	assert(fail("pair", "seven", ""), "blocked", "budget_exhausted", "stop")
	var restored GoalState
	must(t, json.Unmarshal(jsonBytes(r.Goal), &restored))
	for _, bad := range []string{`{}`, strings.Replace(string(jsonBytes(first)), `"progress"`, `"legacy"`, 1), strings.Replace(string(jsonBytes(first)), first.Defect.Evidence, "invalid", 1), strings.Replace(string(jsonBytes(first)), "first_observation", "cycle", 1)} {
		if json.Unmarshal([]byte(bad), &GoalRepair{}) == nil {
			t.Fatal("invalid repair accepted", bad)
		}
	}
}

func TestGoalRepeatedWorkerFailureDiagnosesOnlyItsScope(t *testing.T) {
	c, q := goalDemo(t)
	r := Run{ID: uid(), Request: q, State: "running", Epoch: 1, Revision: 1, Tasks: q.Tasks}
	must(t, initGoal(&r, c))
	for _, task := range []string{"a", "b", "a"} {
		a := &Attempt{ID: uid(), Kind: "worker", Task: task, Node: "local", Epoch: 1, Revision: 1, Status: "failed", Error: "demo: exit status 1"}
		r.Attempts = append(r.Attempts, a)
		applyReceipt(&r, a)
	}
	if len(r.Goal.RepairLog) != 3 || r.Goal.RepairLog[2].Progress != "stalled" || !strings.Contains(r.repairFeedback("worker", "a"), "Diagnose") || strings.Contains(r.repairFeedback("worker", "b"), "Diagnose") || r.repairFeedback("plan", "@plan") != "" {
		t.Fatal("retry strategy leaked across tasks", r.Goal.RepairLog)
	}
	r.Request.Checks = append(r.Request.Checks, "second")
	a := &Attempt{ID: uid(), Task: "@integration", Kind: "integration", Epoch: 1, Revision: 1, Status: "failed", Error: "check second failed: exit status 1", Result: Result{Hash: digest([]byte("candidate"))}}
	if r.goalRetryable(a) {
		t.Fatal("diagnosed the wrong check without its prerequisite receipt")
	}
}
