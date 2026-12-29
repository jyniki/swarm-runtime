package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRevisionReusesOnlyExplicitlyPreservedVerifiedWork(t *testing.T) {
	c, q := goalDemo(t)
	c.Providers = idleProviders(t)
	c.Actions["replace"] = []string{"sh", "-c", "printf revised > b"}
	c.Checks["pair"] = []string{"sh", "-c", `test "$(cat a)" = first && test -s b`}
	en, err := engine(c)
	must(t, err)
	defer func() { en.store.close() }()
	r, err := en.create(t.Context(), q, uid())
	must(t, err)
	r.Request.Commander = "codex"
	r.Tasks = nil
	r.Phase = "plan"
	policy, err := checkRoutes(t.Context(), c)
	must(t, err)
	r.ModelPolicy = policy.Fingerprint
	controller := func(_ context.Context, _ Config, s *Run, a *Attempt) (Result, error) {
		ret := Result{Passed: true, Text: "checked both files"}
		if a.Kind == "plan" {
			ret.Plan = slices.Clone(q.Tasks)
			if s.Revision == 2 {
				ret.Plan[1].Action = "replace"
				ret.Preserve = []string{"a", "b"}
			}
		}
		return ret, nil
	}
	en.executors.controller = controller
	advance := func() {
		t.Helper()
		en.mu.Lock()
		err = en.step(r)
		en.mu.Unlock()
		must(t, err)
		en.wg.Wait()
		r, err = en.store.get(r.ID)
		must(t, err)
		if r.State == "blocked" {
			t.Fatal(r.Reason)
		}
	}
	for range 12 {
		advance()
		if r.State == "ready" {
			break
		}
	}
	must(t, r.validateAcceptance())
	first := r.latest("a")
	oldCheck := r.latest("@integration").Checks["pair"]
	oldHash := r.Goal.DeliveryHash
	r, err = en.command(r.ID, Command{Op: "message", Epoch: r.Epoch, Revision: r.Revision, Value: "Keep a unchanged. Replace b with revised."}, uid())
	must(t, err)
	advance()
	advance()
	if r.Goal.Verified || r.Goal.Accepted || r.Goal.DeliveryHash != "" || r.latest("b") != nil {
		t.Fatal("old acceptance or changed worker carried forward")
	}
	if x := r.latest("a"); x == nil || x.Kind != "reuse" || x.ReusedFrom != first.ID {
		t.Fatal("unchanged writer was not reused", x)
	}
	en.store.close()
	en, err = engine(c)
	must(t, err)
	en.executors.controller = controller
	r, err = en.store.get(r.ID)
	must(t, err)
	savedPlan := *r.latest("@plan")
	savedPlan.ContextHash = "different"
	if _, err := recoverAttempt(r, &savedPlan, c); err == nil || err.Error() != "receipt context mismatch" {
		t.Fatal("wrong plan receipt", err)
	}
	original, err := os.ReadFile(first.Result.Patch)
	must(t, err)
	must(t, os.WriteFile(first.Result.Patch, []byte("wrong"), 0600))
	var missing Run
	must(t, json.Unmarshal(jsonBytes(r), &missing))
	missing.Attempts = missing.Attempts[:len(missing.Attempts)-1]
	missing.reuseIndependent()
	if missing.latest("a") != nil {
		t.Error("corrupt candidate incorrectly reused")
	}
	must(t, os.WriteFile(first.Result.Patch, original, 0600))
	for name, change := range map[string]func(*Run){
		"no decision":             func(x *Run) { x.latest("@plan").Result.Preserve = nil },
		"only changed task named": func(x *Run) { x.latest("@plan").Result.Preserve = []string{"b"} },
		"base":                    func(x *Run) { x.Request.Base = "changed" },
		"prior context":           func(x *Run) { x.Attempts[0].ContextHash = "" },
		"request":                 func(x *Run) { x.Request.Goal = "all tasks changed" },
		"instruction":             func(x *Run) { x.Instructions[0] = "change both" },
		"manifest":                func(x *Run) { x.Goal.CheckManifest["pair"] = "replaced" },
		"review":                  func(x *Run) { x.Goal.History[0].Evidence = nil },
		"binding":                 func(x *Run) { x.Goal.History[0].Run = "another" },
		"approval":                func(x *Run) { x.Goal.History[0].Accepted = true },
		"prior verified":          func(x *Run) { x.Goal.History[0].Verified = false },
		"scope":                   func(x *Run) { x.Request.Policy.Scope = []string{"b"} },
		"autonomy":                func(x *Run) { x.Goal.Autonomy = "L2" },
	} {
		t.Run(name, func(t *testing.T) {
			var x Run
			must(t, json.Unmarshal(jsonBytes(r), &x))
			change(&x)
			if x.verifyReusedInputs(artifacts(&x)) == nil {
				t.Fatal("accepted stale reuse")
			}
		})
	}
	for range 12 {
		advance()
		if r.State == "ready" {
			break
		}
	}
	must(t, r.validateAcceptance())
	got, err := os.ReadFile(filepath.Join(r.Delivery, "b"))
	must(t, err)
	if string(got) != "revised" || r.Revision != 2 || r.Goal.Revision != 2 || !r.Goal.Verified || r.Goal.DeliveryHash == oldHash || r.latest("@integration").Checks["pair"] == oldCheck || r.Goal.AttemptsUsed != 9 || r.latest("b").Kind != "worker" {
		t.Fatal("missing fresh verification or duplicate work", r.Goal)
	}
	decision := r.latest("@plan")
	decision.Result.Preserve = nil
	if r.validateAcceptance() == nil {
		t.Error("accepted missing reuse decision")
	}
	decision.Result.Preserve = []string{"a", "b"}
	decision.ContextHash = "changed"
	if r.validateAcceptance() == nil {
		t.Error("accepted changed plan context")
	}
	decision.ContextHash = r.planContext()
	must(t, r.validateAcceptance())
	if _, err = en.command(r.ID, Command{Op: "accept", Epoch: r.Epoch, Revision: r.Revision, Value: oldHash}, uid()); err == nil {
		t.Fatal("accepted previous hash")
	}
}
