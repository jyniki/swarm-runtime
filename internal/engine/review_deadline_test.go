package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewDeadlineRecovery(t *testing.T) {
	t.Run("same delivery", func(t *testing.T) { reviewDeadlineRecovery(t, 200, false) })
	t.Run("queued drift", func(t *testing.T) { reviewDeadlineRecovery(t, 200, true) })
	t.Run("gateway 408", func(t *testing.T) { reviewDeadlineRecovery(t, 408, false) })
}

func reviewDeadlineRecovery(t *testing.T, status int, drift bool) {
	c, q := goalDemo(t)
	c.Providers = idleProviders(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	r, err := en.create(t.Context(), q, uid())
	must(t, err)
	r.Request.Commander = "codex"
	policy, err := checkRoutes(t.Context(), c)
	must(t, err)
	r.ModelPolicy = policy.Fingerprint
	en.executors.controller = func(ctx context.Context, c Config, r *Run, a *Attempt) (Result, error) {
		if a.Kind != "review" {
			t.Errorf("unexpected %s", a.Kind)
		}
		if len(r.Attempts) == 4 {
			route := Route{Kind: "controller", Agent: "codex", Provider: "openai", Protocol: "responses", Model: testControllerModel, Routed: testControllerModel, PolicyFingerprint: r.ModelPolicy, Status: status}
			if status == 408 {
				route.Failure = "gateway rejected"
				return Result{Routes: []Route{route}}, errors.New("codex: exit status 1")
			}
			<-ctx.Done()
			route.Failure = "response_truncated"
			return Result{Routes: []Route{route}}, ctx.Err()
		}
		if drift {
			t.Error("changed worktree reached controller")
		}
		return Result{Passed: true, Text: "checked the combined pair"}, nil
	}
	step := func() {
		en.mu.Lock()
		err := en.step(r)
		en.mu.Unlock()
		must(t, err)
		en.wg.Wait()
		r, err = en.store.get(r.ID)
		must(t, err)
	}
	for i := 0; i < 5 && r.State != "blocked"; i++ {
		if r.Phase == "review" {
			en.c.Timeout = 1
		}
		step()
	}
	a := r.latest("@review")
	class, failure := "review_timeout", "response_truncated"
	if status == 408 {
		class, failure = "execution_failed", "gateway_rejected"
	}
	if r.State != "blocked" || a == nil || a.FailureClass != class || a.modelFailure() != failure || len(r.Attempts) != 4 {
		t.Fatalf("timeout was not distinguished: %s, %+v", r.Reason, a)
	}
	en.c.Timeout = c.Timeout
	integration := r.latest("@integration")
	cmd := Command{Op: "retry-review", Task: a.ID, Value: integration.Result.Hash, Epoch: r.Epoch, Revision: r.Revision}
	reject := func(x Command) {
		t.Helper()
		if _, e := en.command(r.ID, x, uid()); e == nil {
			t.Fatal("invalid retry queued", x)
		}
	}
	bad := cmd
	bad.Task = uid()
	reject(bad)
	bad = cmd
	bad.Value = digest([]byte("other"))
	reject(bad)
	path := filepath.Join(r.Delivery, "a")
	must(t, os.WriteFile(path, []byte("edited"), 0600))
	reject(cmd)
	must(t, os.WriteFile(path, []byte("first"), 0600))
	for name, mutate := range map[string]func(*Run){
		"other rejection":    func(r *Run) { r.latest("@review").Result.Routes[0].Status = 503 },
		"missing receipt":    func(r *Run) { r.latest("@review").Result.Routes = nil },
		"wrong protocol":     func(r *Run) { r.latest("@review").Result.Routes[0].Protocol = "messages" },
		"wrong provider":     func(r *Run) { r.latest("@review").Result.Routes[0].Provider = "deepseek" },
		"run deadline":       func(r *Run) { r.latest("@review").FailureClass = "run_deadline" },
		"unknown gateway":    func(r *Run) { r.latest("@review").Result.Routes[0].Failure = "gateway unavailable" },
		"quota":              func(r *Run) { r.latest("@review").Result.Routes[0].Failure = "quota_exhausted" },
		"rejected":           func(r *Run) { r.latest("@review").FailureClass = "review_rejected" },
		"stale checks":       func(r *Run) { r.latest("@integration").Checks = nil },
		"exhausted attempts": func(r *Run) { r.Goal.Budget.MaxAttempts = r.Goal.AttemptsUsed },
		"expired":            func(r *Run) { r.Deadline = 1 },
		"stale policy":       func(r *Run) { r.ModelPolicy = digest([]byte("other")) },
		"changed route":      func(r *Run) { r.latest("@review").Result.Routes[0].Routed = "other" },
		"exhausted repairs":  func(r *Run) { r.Goal.Budget.MaxRepairs = 1; r.Goal.Repairs = 1 },
		"exhausted requests": func(r *Run) { r.Goal.Budget.MaxRequests = 1; r.Requests = 1 },
		"unknown":            func(r *Run) { r.Attempts[0].Status = "unknown" },
	} {
		clone, e := en.store.get(r.ID)
		must(t, e)
		mutate(clone)
		if en.checkSnapshot(t.Context(), clone, cmd) == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	r, err = en.command(r.ID, cmd, "review-once")
	must(t, err)
	if r.Phase != "review" || r.State != "queued" || r.Goal.Repairs != 1 || len(r.Goal.RepairLog) != 1 {
		t.Fatal("not scoped to review")
	}
	item := r.Goal.RepairLog[0]
	if item.Attempt != a.ID || item.Action != "retry_review" || item.PassedChecks != 1 || len(item.Defect.Artifacts) != 1 || item.Defect.Artifacts[0] != cmd.Value {
		t.Fatal(item)
	}
	var parsed GoalRepair
	must(t, json.Unmarshal(jsonBytes(item), &parsed))
	item.Defect.Artifacts = nil
	if json.Unmarshal(jsonBytes(item), &parsed) == nil {
		t.Fatal("accepted missing delivery hash")
	}
	if drift {
		must(t, os.WriteFile(path, []byte("changed while queued"), 0600))
		step()
		if r.State != "blocked" || r.Goal.Verified || len(r.Attempts) != 5 || r.latest("@review").Error != "delivery has unstaged changes" {
			t.Fatal("changed delivery was not blocked", r.Reason)
		}
		return
	}
	step()
	if r.State != "ready" || !r.Goal.Verified || r.Goal.Accepted || r.Goal.DeliveryHash != cmd.Value || r.latest("@integration").ID != integration.ID || len(r.Attempts) != 5 || r.latest("@review").ID == a.ID {
		t.Fatalf("invalid delivery after retry: %+v", r)
	}
	_, err = en.command(r.ID, cmd, "review-once")
	must(t, err)
	reject(cmd)
	r, err = en.store.get(r.ID)
	must(t, err)
	if len(r.Attempts) != 5 || r.Goal.Repairs != 1 {
		t.Fatal("duplicate retry")
	}
}
