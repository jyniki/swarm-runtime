package main

import (
	"context"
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
	approved, err := en.command(r.ID, cmd, "approval")
	must(t, err)
	if !approved.Goal.Accepted || len(approved.Attempts) != 3 {
		t.Fatal("acceptance not recorded separately")
	}
	if _, err := en.command(r.ID, Command{Op: "cancel", Epoch: 1, Revision: 1}, uid()); err == nil {
		t.Fatal("cancelled a delivered goal")
	}
	r.latest("@integration").Checks = nil
	r.resetGoal()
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
	r, err = en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "blocked")
	if r.Goal.Repairs != 1 || !strings.Contains(r.Reason, "no progress") || r.Goal.Verified {
		t.Fatal("unbounded retries or false verification", r.Reason)
	}
}

func TestGoalReadOnlyAndScope(t *testing.T) {
	c, q := goalDemo(t)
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
	if r.Delivery != "" || len(r.Attempts) != 1 || !r.Goal.Verified || r.Goal.Endpoint != "report" || !strings.Contains(r.Summary, "base") {
		t.Fatal("incorrect read-only endpoint")
	}
}
