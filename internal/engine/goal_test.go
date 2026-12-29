package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func goalDemo(t *testing.T) (Config, Request) {
	t.Helper()
	c, _ := fixture(t)
	q := makeRun(task("a", "one", "a"), task("b", "two", "b"))
	c.Checks["pair"] = []string{"sh", "-c", `test "$(cat a b)" = firstsecond`}
	q.Checks = []string{"pair"}
	q.Policy = &GoalPolicy{Criteria: []string{"combined contents"}, Scope: []string{"a", "b"}}
	return c, q
}
func TestGoalDeliveryAndSeparateAcceptance(t *testing.T) {
	c, q := goalDemo(t)
	en := start(t, c)
	r, err := en.create(context.Background(), q, "delivery")
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	g := r.Goal
	if !g.Verified || g.Accepted || g.Autonomy != "L3" || g.AttemptsUsed != 3 || g.Repairs != 0 || len(g.Decisions) != 0 || len(g.Evidence) != 1 || g.Evidence[0].Hash != g.DeliveryHash || g.Evidence[0].Run != r.ID || g.Evidence[0].Base != r.Request.Base {
		t.Fatal("goal did not produce a single verified delivery", g)
	}
	var report map[string]any
	must(t, json.Unmarshal(jsonBytes(evidenceFor(r)), &report))
	if report["schema"] != Protocol || report["goal_id"] != g.ID || report["goal_revision"] != float64(g.Revision) || report["base"] != r.Request.Base || report["delivery_hash"] != g.DeliveryHash {
		t.Fatal("unbound delivery evidence", report)
	}
	g.DeliveryHash = digest([]byte("drift"))
	must(t, json.Unmarshal(jsonBytes(evidenceFor(r)), &report))
	if report["delivery_hash"] != "" {
		t.Fatal("unverified delivery exported", report)
	}
	g.DeliveryHash = g.Evidence[0].Hash
	if dirty, err := gStatus(c.Projects["sample"]); err != nil || dirty != "" {
		t.Fatal("source checkout changed", dirty, err)
	}
	cmd := Command{Op: "accept", Epoch: r.Epoch, Revision: r.Revision, Value: g.DeliveryHash}
	path := filepath.Join(r.Delivery, "a")
	must(t, os.WriteFile(path, []byte("changed"), 0600))
	if _, err = en.command(r.ID, cmd, "approval"); err == nil {
		t.Fatal("accepted changed worktree")
	}
	must(t, os.WriteFile(path, []byte("first"), 0600))
	patch := r.latest("@integration").Result.Patch
	b, err := os.ReadFile(patch)
	must(t, err)
	must(t, os.WriteFile(patch, []byte("tampered"), 0600))
	if _, err = en.command(r.ID, cmd, "approval"); err == nil {
		t.Fatal("accepted a changed review patch")
	}
	must(t, os.WriteFile(patch, b, 0600))
	approved, err := en.command(r.ID, cmd, "approval")
	must(t, err)
	if !approved.Goal.Accepted || len(approved.Attempts) != 3 {
		t.Fatal("acceptance not recorded separately")
	}
	if _, err := en.command(r.ID, Command{Op: "cancel", Epoch: 1, Revision: 1}, uid()); err == nil {
		t.Fatal("cancelled a delivered goal")
	}
	r.latest("@integration").Checks = nil
	r.Goal.Reset(time.Now())
	if r.judgeGoal() == nil || r.Goal.Verified {
		t.Fatal("accepted a missing check receipt")
	}
}
func gStatus(root string) (string, error) {
	return g(context.Background(), root, "status", "--porcelain")
}

func TestGoalGateIsolationAndExpiry(t *testing.T) {
	c, q := goalDemo(t)
	q.Policy.Autonomy = "L2"
	q.Policy.Milestones = []string{"a"}
	en := start(t, c)
	r, err := en.create(context.Background(), q, "local-gate")
	must(t, err)
	r = waitFor(t, en, r.ID, "waiting")
	if len(r.Attempts) != 1 || r.latest("b").Status != "done" || r.latest("a") != nil {
		t.Fatal("gate did not isolate branch")
	}
	cmd := Command{Op: "decide", Value: "approve", Task: r.Goal.Decisions[0].ID, Epoch: 1, Revision: 1}
	_, err = en.command(r.ID, cmd, "decision")
	must(t, err)
	_, err = en.command(r.ID, cmd, "decision")
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	if len(r.Attempts) != 3 || r.Goal.Decisions[0].Status != "approved" {
		t.Fatal("duplicate or missing work")
	}
	q.Policy = &GoalPolicy{Autonomy: "L1"}
	r, err = en.create(context.Background(), q, "plan-gate")
	must(t, err)
	r = waitFor(t, en, r.ID, "waiting")
	if len(r.Attempts) != 0 {
		t.Fatal("work before approval")
	}
	en.mu.Lock()
	r.Goal.Decisions[0].Expires = time.Unix(1, 0).UTC().Format(time.RFC3339Nano)
	err = en.store.record(r, "test.expired", nil)
	en.mu.Unlock()
	must(t, err)
	cmd.Task = r.Goal.Decisions[0].ID
	if _, err = en.command(r.ID, cmd, "expired"); err == nil {
		t.Fatal("expired decision accepted")
	}
	en.notify()
	r = waitFor(t, en, r.ID, "blocked")
	if len(r.Attempts) > 0 || r.Goal.Decisions[0].Status != "expired" {
		t.Fatal("expired gate dispatched")
	}
}

func TestGoalBudgetSingleActiveAndRestart(t *testing.T) {
	c, q := goalDemo(t)
	q.Policy.GoalID = "stable"
	q.Policy.Budget.MaxAttempts = 3
	q.Policy.Autonomy = "L2"
	q.Policy.Milestones = []string{"a"}
	en, err := engine(c)
	must(t, err)
	ctx := context.Background()
	starts := make(chan *Run, 2)
	for range 2 {
		go func() { r, _ := en.create(ctx, q, uid()); starts <- r }()
	}
	r, other := <-starts, <-starts
	if (r == nil) == (other == nil) {
		t.Fatal("expected one winner")
	}
	if r == nil {
		r = other
	}
	en.store.close()
	en = start(t, c)
	r = waitFor(t, en, r.ID, "waiting")
	if _, err = en.create(ctx, q, uid()); err == nil {
		t.Fatal("waiting goal lost ownership through restart")
	}
	_, err = en.command(r.ID, Command{Op: "cancel", Revision: 1, Epoch: 1}, uid())
	must(t, err)
	waitFor(t, en, r.ID, "cancelled")
	next, err := en.create(ctx, q, uid())
	must(t, err)
	next = waitFor(t, en, next.ID, "waiting")
	if next.Goal.Revision != 2 || next.Deadline != r.Deadline || next.Goal.AttemptsUsed != 2 {
		t.Fatalf("budget was reset: %+v", next.Goal)
	}
	_, err = en.command(next.ID, Command{Op: "decide", Task: next.Goal.Decisions[0].ID, Value: "approve", Epoch: 1, Revision: 1}, uid())
	must(t, err)
	next = waitFor(t, en, next.ID, "blocked")
	if next.Goal.AttemptsUsed != 3 || len(next.Attempts) != 2 || !strings.Contains(next.Reason, "budget") {
		t.Fatal("overran goal budget", next.Reason)
	}
}

func TestRepairRespectsRemainingDeliveryAttempts(t *testing.T) {
	for _, tc := range []struct {
		kind, commander, endpoint string
		minimum                   int
	}{
		{"integration", "codex", "worktree", 4},
		{"review", "codex", "worktree", 4},
		{"worker", "codex", "worktree", 3},
		{"worker", "manual", "worktree", 2},
		{"integration", "manual", "worktree", 3},
		{"worker", "codex", "report", 1},
	} {
		for remaining := 0; remaining <= tc.minimum; remaining++ {
			level := "L3"
			if tc.endpoint == "report" {
				level = "L0"
			}
			r := Run{ID: "run", Revision: 1, Epoch: 1, State: "running",
				Request: Request{Commander: tc.commander, Tasks: []Task{{ID: "a"}, {ID: "b"}}, Policy: &GoalPolicy{Autonomy: level}},
				Goal: &GoalState{Endpoint: tc.endpoint, Autonomy: level, Revision: 1, AttemptsUsed: 4,
					Budget: GoalBudget{MaxAttempts: 4 + remaining, MaxRepairs: 1}}}
			x := &Attempt{ID: "failed", Kind: tc.kind, Task: "a", Revision: 1, Status: "failed", Error: "check verify failed: exit 1"}
			reason := x.Error
			if tc.kind == "review" {
				x.Error = "review rejected"
				x.Result.Text = "missing boundary check"
				reason = x.Result.Text
			}
			r.Attempts = []*Attempt{x}
			r.repairGoal(x)
			if remaining < tc.minimum {
				if r.State != "blocked" || r.Goal.Repairs != 0 || r.Goal.RepairLog[0].Action != "stop_budget" || r.Revision != 1 || x.Status != "failed" || !strings.Contains(r.Reason, reason) {
					t.Errorf("started impossible repair for %+v with %d attempts left", tc, remaining)
				}
			} else if r.Goal.Repairs != 1 || x.Status != "superseded" || r.State == "blocked" {
				t.Errorf("prevented affordable repair for %+v: %s", tc, r.Reason)
			}
		}
	}
}

func TestGoalBoundedRepair(t *testing.T) {
	c, q := goalDemo(t)
	marker := filepath.Join(home(), "once")
	c.Checks["firstFails"] = []string{"sh", "-c", `if ! test -f "$1"; then touch "$1"; exit 2; fi`, "test", marker}
	c.Checks["fail"] = []string{"false"}
	en := start(t, c)
	q.Checks = append(q.Checks, "firstFails")
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	if r.Revision != 2 || r.Goal.Revision != 1 || r.Goal.Repairs != 1 || !r.Goal.Verified || r.Goal.Evidence[0].Revision != 2 {
		t.Fatal("failed to repair check", r.Goal)
	}
	q.Checks = []string{"fail"}
	q.Policy.Budget.MaxRepairs = 1
	r, err = en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "blocked")
	if r.Goal.Repairs != 1 || !strings.Contains(r.Reason, "budget exhausted") || r.Goal.Verified {
		t.Fatal("unbounded retries or false verification", r.Reason)
	}
}

func TestGoalReadOnlyAndScope(t *testing.T) {
	c, q := goalDemo(t)
	c.MaxAttempts = 48
	en := start(t, c)
	for _, p := range []*GoalPolicy{{Autonomy: "L4", Protected: []string{"A"}}, {Autonomy: "L0"}, {Scope: []string{"a"}}, {Autonomy: "L8"}, {Quality: "skip"}, {Budget: GoalBudget{MaxAttempts: c.MaxAttempts + 1}}} {
		q.Policy = p
		if _, err := en.create(context.Background(), q, uid()); err == nil {
			t.Fatalf("unauthorized grant accepted %+v", p)
		}
	}
	q = makeRun(task("report", "noop"))
	q.Policy = &GoalPolicy{Autonomy: "L0"}
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	if r.Delivery != "" || len(r.Attempts) != 1 || !r.Goal.Verified || r.Goal.DeliveryHash != digest([]byte(r.Summary)) || r.Goal.Endpoint != "report" || !strings.Contains(r.Summary, "base") {
		t.Fatal("incorrect read-only endpoint")
	}
}

func TestGoalEvidenceBindingAndReview(t *testing.T) {
	c, q := goalDemo(t)
	c.Checks["second"] = []string{"sh", "-c", `test "$(cat b)" = second`}
	q.Checks = []string{"pair", "second"}
	q.Policy.Criteria = []string{"pair contents", "second contents"}
	en := start(t, c)
	if _, err := en.create(context.Background(), q, uid()); err == nil {
		t.Fatal("unmapped criteria accepted")
	}
	q.Policy.CriterionChecks = map[string][]string{"pair contents": {"pair"}, "second contents": {"second"}}
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	if !r.Goal.Verified || len(r.Goal.Evidence) != 2 || r.Goal.Evidence[0].Receipts["pair"] == "" || r.Goal.Evidence[1].Receipts["second"] == "" || len(r.Goal.Evidence[1].Receipts) != 1 {
		t.Fatal("wrong evidence binding")
	}
	r.Goal.Reset(time.Now())
	// Simulate the controller decision at the receipt boundary only. No models.
	r.Request.Commander = "codex"
	review := &Attempt{ID: uid(), Kind: "review", Task: "@review", Epoch: r.Epoch, Revision: r.Revision, Status: "done", Result: Result{Passed: true, Text: "looks good"}}
	r.Attempts = append(r.Attempts, review)
	if err := r.judgeGoal(); err == nil {
		t.Fatal("vague review accepted")
	}
	review.Result.Text = `[{"check":"second","finding":"two"},{"check":"pair","finding":"both"}]`
	if err := r.judgeGoal(); err == nil {
		t.Fatal("misbound findings accepted")
	}
	review.Result.Text = `[{"check":"pair","finding":"both"},{"check":"second","finding":"two"}]`
	must(t, r.judgeGoal())
	if !strings.Contains(r.Goal.Evidence[1].Review, "two") {
		t.Fatal("review finding not retained")
	}
	r.Goal.Reset(time.Now())
	r.latest("@integration").Outputs["pair"] = digest([]byte("edited"))
	if err := r.judgeGoal(); err == nil {
		t.Fatal("changed receipt accepted")
	}
	review.Result.Passed = false
	review.Result.Text = "test coverage gap"
	r.State = "running"
	applyReceipt(r, review)
	if r.Phase != "plan" || r.State != "queued" || r.Revision != 2 || r.Goal.Revision != 1 || r.Goal.Repairs != 1 || r.Delivery != "" {
		t.Fatalf("review rejection did not replan: %+v", r.Goal)
	}
}

func TestGoalFaultIsolationAfterRestart(t *testing.T) {
	c, q := goalDemo(t)
	q.Tasks = append(q.Tasks, task("dependent", "noop"))
	q.Tasks[2].Depends = []string{"a"}
	en, err := engine(c)
	must(t, err)
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	lost := &Attempt{ID: uid(), Kind: "worker", Task: "a", Node: "local", Epoch: 1, Revision: 1, Status: "running", Started: now()}
	r.State = "running"
	r.Goal.AttemptsUsed = 1
	r.Attempts = []*Attempt{lost}
	must(t, en.store.record(r, "attempt.started", lost))
	en.store.close()
	en = start(t, c)
	en.notify()
	r = waitFor(t, en, r.ID, "blocked")
	if len(r.Attempts) != 2 || r.latest("a").ID != lost.ID || r.latest("a").Status != "unknown" || r.latest("dependent") != nil || r.latest("b") == nil || r.latest("b").Status != "done" {
		t.Fatal("unknown worker replayed or independent branch blocked")
	}
	cmd := Command{Op: "retry", Task: "a", Epoch: 1, Revision: 1}
	if _, err := en.command(r.ID, cmd, uid()); err == nil {
		t.Fatal("retried unknown outcome")
	}
	_, err = en.command(r.ID, Command{Op: "reconcile", Task: lost.ID, Value: "confirmed-inactive", Epoch: 1, Revision: 1}, uid())
	must(t, err)
	_, err = en.command(r.ID, cmd, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	if len(r.Attempts) != 5 || r.Goal.AttemptsUsed != 5 || r.Goal.Repairs != 1 {
		t.Fatal("duplicate dispatch after reconciliation")
	}
	if item := r.Goal.RepairLog[0]; item.Strategy != "reconcile" || item.Reason != "confirmed_inactive" || item.Defect.Actual != "reconciled_inactive" {
		t.Fatal("reconciled outcome treated as an automatic repair", item)
	}
}

func TestGoalCheckPolicyDrift(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	en.store.close()
	c.Checks["pair"] = []string{"true"}
	en = start(t, c)
	en.notify()
	r = waitFor(t, en, r.ID, "blocked")
	if len(r.Attempts) != 0 || !strings.Contains(r.Reason, "manifest") {
		t.Fatal("resumed under changed checks")
	}
}

func TestGoalWorkerRetryPreservesSiblingAndRejectsStaleEvidence(t *testing.T) {
	c, q := goalDemo(t)
	c.Actions["flaky"] = []string{"sh", "-c", `if ! test -f "$1"; then touch "$1"; printf broken > a; echo private-diagnostic; else printf first > a; fi; test "$(cat a)" = first`, "test", filepath.Join(home(), "worker-once")}
	q.Tasks[0].Action = "flaky"
	en := start(t, c)
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	counts := map[string]int{}
	for _, a := range r.Attempts {
		counts[a.Task]++
	}
	if counts["b"] != 1 || counts["a"] != 2 || counts["@integration"] != 1 || r.Goal.Repairs != 1 || r.Revision != 1 {
		t.Fatal("retry did not preserve independent work", counts)
	}
	item := r.Goal.RepairLog[0]
	if item.Progress != "unknown" || item.Reason != "first_observation" || item.Strategy != "retry_scope" || item.Defect.Owner != "a" || item.Defect.Actual != "worker_failed" || item.Defect.Expected != "worker_success" || len(item.Defect.Evidence) != 64 || strings.Contains(string(jsonBytes(item)), "private-diagnostic") {
		t.Fatal("incorrect failure attribution or unredacted log", item)
	}
	if !r.Goal.Verified || r.Goal.Evidence[0].Attempt != r.latest("@integration").ID || item.Attempt == r.latest("a").ID {
		t.Fatal("fresh delivery missing")
	}
	must(t, r.validateAcceptance())
	if dirty, err := gStatus(c.Projects["sample"]); err != nil || dirty != "" {
		t.Fatal("source checkout changed", dirty, err)
	}
	r.Goal.Evidence[0].Hash = digest([]byte("stale"))
	if err = r.validateAcceptance(); err == nil {
		t.Fatal("accepted stale evidence")
	}
}

func TestConcurrentGoalsShareSlotsAndCancelIndependently(t *testing.T) {
	c, first := goalDemo(t)
	c.Parallel = 2
	c.WriteSlots = 2
	c.Actions["hold"] = []string{"sh", "-c", `sleep 12; printf first > a`}
	first.Tasks[0].Action = "hold"
	c.Actions["hold2"] = []string{"sh", "-c", `sleep 12; printf second > b`}
	first.Tasks[1].Action = "hold2"
	en, err := engine(c)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a, err := en.create(ctx, first, "long")
	must(t, err)
	short := makeRun(task("report", "noop"))
	short.Policy = &GoalPolicy{Autonomy: "L0"}
	b, err := en.create(ctx, short, "quick")
	must(t, err)
	go func() { en.loop(ctx); close(done) }()
	defer func() { cancel(); <-done; en.store.close() }()
	finished := waitFor(t, en, b.ID, "ready")
	other, e := en.store.get(a.ID)
	must(t, e)
	if !other.working() || !finished.Goal.Verified || finished.Goal.AttemptsUsed != 1 {
		t.Fatal("one goal monopolized the worker pool")
	}
	_, err = en.command(a.ID, Command{Op: "cancel", Epoch: other.Epoch, Revision: other.Revision}, "cancel-long")
	must(t, err)
	waitFor(t, en, a.ID, "cancelled")
	again, err := en.store.get(b.ID)
	must(t, err)
	if again.State != "ready" || again.Goal.DeliveryHash != finished.Goal.DeliveryHash {
		t.Fatal("cross-goal cancellation")
	}
}

func TestGoalMilestoneBindsInputs(t *testing.T) {
	c, q := goalDemo(t)
	q.Policy.Autonomy = "L2"
	q.Policy.Milestones = []string{"@plan", "a", "@integration"}
	q.Tasks[0].Depends = []string{"b"}
	en := start(t, c)
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	for i, want := range q.Policy.Milestones {
		r = waitFor(t, en, r.ID, "waiting")
		if len(r.Goal.Decisions) != i+1 || r.Goal.Decisions[i].Task != want || len(r.Attempts) != i {
			t.Fatal("decision exposed before its inputs", want)
		}
		cmd := Command{Op: "decide", Task: r.Goal.Decisions[i].ID, Value: "approve", Epoch: r.Epoch, Revision: r.Revision}
		if want == "a" {
			clone, err := en.store.get(r.ID)
			must(t, err)
			clone.latest("b").Result.Hash = digest([]byte("changed"))
			if clone.decide(cmd) == nil {
				t.Fatal("approved stale milestone inputs")
			}
		}
		_, err = en.command(r.ID, cmd, uid())
		must(t, err)
	}
	r = waitFor(t, en, r.ID, "ready")
	if len(r.Attempts) != 3 || !r.Goal.Verified {
		t.Fatal("did not integrate after final gate")
	}
}

func TestGoalCancellationKeepsUnknownBlocked(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	a := &Attempt{ID: uid(), Task: "a", Kind: "worker", Node: "local", Epoch: r.Epoch, Revision: r.Revision, Status: "unknown", Started: now()}
	r.Attempts = []*Attempt{a}
	r.State = "running"
	must(t, en.store.record(r, "test.unknown", a))
	r, err = en.command(r.ID, Command{Op: "cancel", Epoch: r.Epoch, Revision: r.Revision}, uid())
	must(t, err)
	must(t, en.step(r))
	got, err := en.store.get(r.ID)
	must(t, err)
	if got.State != "blocked" || !got.hasUnknown() || !got.CancelRequested {
		t.Fatalf("unknown cancellation was finalized: %s %s", got.State, got.Reason)
	}
	if _, err = en.command(r.ID, Command{Op: "retry", Task: "a", Epoch: got.Epoch, Revision: got.Revision}, uid()); err == nil {
		t.Fatal("retried cancelled work")
	}
	got, err = en.command(r.ID, Command{Op: "reconcile", Task: a.ID, Value: "confirmed-inactive", Epoch: got.Epoch, Revision: got.Revision}, uid())
	must(t, err)
	must(t, en.step(got))
	if got.State != "cancelled" || len(got.Attempts) != 1 {
		t.Fatal("cancel did not settle after reconciliation")
	}
}

func TestGoalRejectionCycleAndRevisedHistory(t *testing.T) {
	c, q := goalDemo(t)
	r := &Run{ID: uid(), Request: q, State: "running", Epoch: 1, Revision: 1, Tasks: q.Tasks}
	must(t, initGoal(r, c))
	r.Request.Commander = "codex"
	for _, content := range []string{"first", "second", "first"} {
		r.State = "running"
		r.Tasks = q.Tasks
		integration := &Attempt{ID: uid(), Task: "@integration", Kind: "integration", Epoch: r.Epoch, Revision: r.Revision, Status: "done", Result: Result{Hash: digest([]byte(content)), Passed: true}}
		review := &Attempt{ID: uid(), Task: "@review", Kind: "review", Epoch: r.Epoch, Revision: r.Revision, Status: "done", Result: Result{Text: "new wording " + uid()}}
		r.Attempts = append(r.Attempts, integration, review)
		applyReceipt(r, review)
		if r.State != "queued" {
			t.Fatal("premature stop")
		}
	}
	if r.State != "queued" || r.Goal.Repairs != 3 || len(r.Goal.History) != 3 || r.Goal.RepairLog[2].Action != "replan" {
		t.Fatal("repeated review failure stopped without an explicit limit")
	}
	last := r.Goal.RepairLog[2]
	if last.Progress != "oscillating" || last.Reason != "cycle" || last.Strategy != "split_plan" || last.Defect.Artifacts[0] != digest([]byte("first")) || last.Defect.Owner != "" || !strings.Contains(r.repairFeedback("plan", "@plan"), "Split") {
		t.Fatal("oscillation did not change planning guidance", last)
	}
}

func TestGoalSingleSlotRoundRobin(t *testing.T) {
	c, q := goalDemo(t)
	c.Parallel = 1
	c.WriteSlots = 1
	en, err := engine(c)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var ids []string
	for range 3 {
		r, e := en.create(ctx, q, uid())
		must(t, e)
		ids = append(ids, r.ID)
	}
	go func() { en.loop(ctx); close(done) }()
	defer func() { cancel(); <-done; en.store.close() }()
	var firstEnd, secondStart time.Time
	for _, id := range ids {
		r := waitFor(t, en, id, "ready")
		if len(r.Attempts) != 3 {
			t.Fatal("wrong invocation count")
		}
		end, e := time.Parse(time.RFC3339Nano, r.Attempts[0].Ended)
		must(t, e)
		start, e := time.Parse(time.RFC3339Nano, r.Attempts[1].Started)
		must(t, e)
		if end.After(firstEnd) {
			firstEnd = end
		}
		if secondStart.IsZero() || start.Before(secondStart) {
			secondStart = start
		}
	}
	if firstEnd.After(secondStart) {
		t.Fatal("a goal reacquired the only slot before its peers started")
	}
}

func TestRepairEvidenceDoesNotEscapeItsScope(t *testing.T) {
	for _, kind := range []string{"integration", "review", "worker"} {
		r := Run{ID: "one", Revision: 1, Epoch: 1, Instructions: []string{"original"}, Goal: &GoalState{Revision: 1, Budget: GoalBudget{MaxRepairs: 2, MaxAttempts: 12}}}
		x := &Attempt{ID: "failed", Task: "writer", Kind: kind, Revision: 1, Status: "failed", Error: "failure", Result: Result{Text: "private correction"}}
		r.Attempts = []*Attempt{x}
		r.repairGoal(x)
		if len(r.Instructions) != 1 || r.repairFeedback("worker", "other") != "" || r.repairFeedback("review", "writer") != "" {
			t.Fatal("shared feedback:", kind)
		}
		if (r.repairFeedback("plan", "@plan") != "") != (kind != "worker") || (r.repairFeedback("worker", "writer") != "") != (kind == "worker") {
			t.Fatal("wrong recipient:", kind)
		}
		r.Goal.Revision++
		if r.repairFeedback("worker", "writer") != "" || r.repairFeedback("plan", "@plan") != "" {
			t.Fatal("stale feedback:", kind)
		}
	}
}

func TestGoalExplicitRequestLimitAcrossRuns(t *testing.T) {
	for _, limit := range []int{0, 2} {
		c, q := goalDemo(t)
		q.Policy.GoalID = "carry"
		q.Policy.Budget.MaxRequests = limit
		en, err := engine(c)
		must(t, err)
		r, err := en.create(t.Context(), q, uid())
		must(t, err)
		if r.Goal.Budget.MaxRequests != limit {
			t.Fatal("unexpected default request limit")
		}
		must(t, reserve(t.Context(), r.ID, limit, 2))
		r.State = "cancelled"
		must(t, en.store.record(r, "cancelled", nil))
		next, err := en.create(t.Context(), q, uid())
		en.store.close()
		if limit > 0 {
			if err == nil {
				t.Fatal("explicit limit reset")
			}
		} else if err != nil || next.Goal.PriorRequests != 2 {
			t.Fatal("lost unlimited goal accounting", err)
		}
	}
}
