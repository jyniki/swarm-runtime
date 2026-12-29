package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRepairReusesVerifiedDependencyGraph(t *testing.T) {
	c, q := goalDemo(t)
	c.Providers = idleProviders(t)
	c.Actions["report"] = []string{"sh", "-c", `cat combined > report`}
	c.Actions["note"] = []string{"sh", "-c", `printf old > note`}
	c.Actions["fix"] = []string{"sh", "-c", `printf fixed > note`}
	q.Policy.Scope = []string{"a", "b", "combined", "report", "note"}
	q.Checks = []string{"verify"}
	q.Policy.Criteria = []string{"joined report", "format note"}
	q.Policy.CriterionChecks = map[string][]string{"joined report": {"verify"}, "format note": {"verify"}}
	c.Checks["verify"] = []string{"sh", "-c", `test "$(cat report)" = firstsecond && test -f note`}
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
	plan := []Task{task("report", "report", "report"), task("join", "join", "combined"), task("a", "one", "a"), task("b", "two", "b"), task("note", "note", "note")}
	plan[0].Depends = []string{"join", "a"}
	plan[1].Depends = []string{"a", "b"}
	controller := func(ctx context.Context, c Config, r *Run, a *Attempt) (Result, error) {
		if a.Kind == "plan" {
			next := slices.Clone(plan)
			if r.Revision == 2 {
				next[4].Action = "fix"
			}
			return Result{Passed: true, Plan: next}, nil
		}
		if r.Revision == 1 {
			return Result{Text: "fix the note only"}, nil
		}
		return Result{Passed: true, Text: `[{"check":"verify","finding":"joined"},{"check":"verify","finding":"fixed note"}]`}, nil
	}
	en.executors.controller = controller
	var before []byte
	for range 16 {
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
		if r.Revision == 2 && r.Phase == "plan" {
			before = jsonBytes(r)
		}
		if r.Revision == 2 && r.Phase == "execute" && r.latest("note") == nil {
			en.store.close()
			en, err = engine(c)
			must(t, err)
			en.executors.controller = controller
			r, err = en.store.get(r.ID)
			must(t, err)
			var drift Run
			must(t, json.Unmarshal(jsonBytes(r), &drift))
			for _, x := range drift.Attempts {
				if x.Task == "a" && x.Kind == "worker" {
					x.ContextHash = digest([]byte("changed"))
				}
			}
			if drift.verifyReusedInputs(artifacts(&drift)) == nil {
				t.Error("accepted changed source context after restart")
			}
		}
		if r.State == "ready" {
			break
		}
	}
	if r.State != "ready" || !r.Goal.Verified || len(before) == 0 {
		t.Fatalf("incomplete: %s", r.State)
	}
	var workers, reused []string
	var checks []string
	for _, a := range r.Attempts {
		switch a.Kind {
		case "worker":
			workers = append(workers, a.Task)
		case "reuse":
			reused = append(reused, a.Task)
			if a.ReusedFrom == "" || len(a.Result.Routes) != 0 || a.Result.Session != "" {
				t.Fatal("invalid provenance", a)
			}
		case "integration":
			checks = append(checks, a.Checks["verify"])
		}
	}
	slices.Sort(workers)
	slices.Sort(reused)
	if !slices.Equal(workers, []string{"a", "b", "join", "note", "note", "report"}) || !slices.Equal(reused, []string{"a", "b", "join", "report"}) || r.Goal.AttemptsUsed != 12 {
		t.Errorf("workers=%v reused=%v charged=%d", workers, reused, r.Goal.AttemptsUsed)
	}
	if len(checks) != 2 || checks[0] == checks[1] || checks[1] == "" {
		t.Fatal("missing fresh checks", checks)
	}
	for file, want := range map[string]string{"report": "firstsecond", "note": "fixed"} {
		b, err := os.ReadFile(filepath.Join(r.Delivery, file))
		must(t, err)
		if string(b) != want {
			t.Fatal(file, string(b))
		}
	}
	if dirty, err := gStatus(r.Path); err != nil || dirty != "" {
		t.Fatal("dirty original", dirty, err)
	}
	var damaged Run
	must(t, json.Unmarshal(jsonBytes(r), &damaged))
	for _, x := range damaged.Attempts {
		if x.Task == "a" && x.Kind == "worker" {
			x.ContextHash = digest([]byte("changed"))
		}
	}
	note := damaged.latest("note")
	note.Status = "running"
	note.Result = Result{}
	receipt, err := recoverAttempt(&damaged, note, c)
	if err != nil || receipt.Status != "done" {
		t.Errorf("unrelated input blocked note recovery: %v", err)
	}
	must(t, r.validateAcceptance())
	changed, err := en.command(r.ID, Command{Op: "message", Epoch: r.Epoch, Revision: r.Revision, Value: "new note request"}, uid())
	must(t, err)
	must(t, en.step(changed))
	en.store.close()
	en, err = engine(c)
	must(t, err)
	changed, err = en.store.get(r.ID)
	must(t, err)
	changed.Tasks = []Task{task("replacement", "fix", "note")}
	if previous := previousDelivery(changed); previous == nil || previous["hash"] != r.Goal.DeliveryHash {
		t.Error("lost previous delivery after user message and restart")
	}
	for _, a := range r.Attempts {
		if a.Kind == "worker" && (a.Task == "a" || a.Task == "note" && a.Revision == 2) {
			a.Result.JcodeWriteCalls++
			if r.validateAcceptance() == nil {
				t.Errorf("accepted modified %s write count", a.Task)
			}
			a.Result.JcodeWriteCalls--
		}
	}
	r.Selections["choice"] = "a"
	if r.validateAcceptance() == nil {
		t.Error("changed selection passed acceptance")
	}
	delete(r.Selections, "choice")
	r.latest("a").Result.Text = "altered after integration"
	if r.validateAcceptance() == nil || evidenceFor(r).ChecksPassed {
		t.Error("changed worker evidence passed acceptance")
	}
	for _, tc := range []struct {
		name   string
		change func(*Run, []Task)
		want   []string
	}{
		{"transitive", func(_ *Run, p []Task) { p[2].Goal = "replace input" }, []string{"b", "note"}},
		{"dependency order", func(_ *Run, p []Task) { p[1].Depends = []string{"b", "a"} }, []string{"a", "b", "note"}},
		{"unchanged", func(_ *Run, p []Task) {}, nil},
		{"expanded scope", func(_ *Run, p []Task) { p[4].Write = []string{"a"} }, []string{"b"}},
		{"changed evidence", func(x *Run, p []Task) { p[4].Action = "fix"; x.Attempts[1].Result.Text = "drift" }, nil},
		{"instructions", func(x *Run, p []Task) { p[4].Action = "fix"; x.Instructions = []string{"new requirements"} }, nil},
		{"gated", func(x *Run, p []Task) { p[4].Action = "fix"; x.Goal.Autonomy = "L2" }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var x Run
			must(t, json.Unmarshal(before, &x))
			x.Tasks = slices.Clone(plan)
			tc.change(&x, x.Tasks)
			x.reuseIndependent()
			var got []string
			for _, a := range x.Attempts {
				if a.Kind == "reuse" {
					got = append(got, a.Task)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("reused %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWithdrawnWriteScopeInvalidatesConsumers(t *testing.T) {
	for _, removed := range []bool{true, false} {
		prior := []Task{task("config", "jcode", "src/config"), task("build", "jcode", "bin"), task("docs", "jcode", "docs"), task("cleanup", "jcode", "src", "tmp")}
		prior[1].Depends = []string{"config"}
		next := slices.Clone(prior[:3])
		next = append(next, task("test", "jcode", "tests"))
		if !removed {
			next = append(next, task("cleanup", "jcode", "tmp"))
		}
		got := reusableWriters(prior, next, func(Task) bool { return true })
		if len(got) != 1 || got[0].ID != "docs" {
			t.Fatalf("removed=%v: stale scope reused: %v", removed, got)
		}
	}
}

func TestArtifactLineageBindsOriginalWorker(t *testing.T) {
	data := Result{Passed: true, Hash: digest([]byte("report")), Files: []string{"report"}, Text: "ready"}
	root := &Attempt{ID: "root", Task: "t", Kind: "worker", Status: "done", Node: "local", Revision: 1, Epoch: 1, Result: data}
	root.Result.JcodeWriteCalls = 1
	mid := &Attempt{ID: "mid", Task: "t", Kind: "reuse", Status: "done", Node: "local", Revision: 2, Epoch: 2, Result: data, ReusedFrom: root.ID}
	leaf := &Attempt{ID: "leaf", Task: "t", Kind: "reuse", Status: "done", Node: "local", Revision: 3, Epoch: 3, Result: data, ReusedFrom: mid.ID}
	r := &Run{Tasks: []Task{task("t", "jcode", "report")}, Attempts: []*Attempt{root, mid, leaf}, Revision: 3, Epoch: 3}
	empty := *r
	empty.Tasks = nil
	if empty.artifactDigest() != "" {
		t.Error("empty plan admitted")
	}
	expected := r.artifactDigest()
	if expected == "" {
		t.Fatal("valid source rejected")
	}
	leaf.Epoch++
	if r.artifactDigest() != "" {
		t.Fatal("stale worker epoch admitted")
	}
	leaf.Epoch--
	root.Result.JcodeWriteCalls = 2
	if r.artifactDigest() == expected {
		t.Error("source write evidence not bound")
	}
	root.Result.JcodeWriteCalls = 1
	mid.ReusedFrom = leaf.ID
	if r.artifactDigest() != "" {
		t.Error("cycle admitted")
	}
	mid.ReusedFrom = root.ID
	r.Attempts = r.Attempts[1:]
	if r.artifactDigest() != "" {
		t.Error("missing origin admitted")
	}
}

func TestStudioArtifactDigestRequiresCompletedWriter(t *testing.T) {
	h := digest([]byte("candidate"))
	r := &Run{ID: uid(), Revision: 2, Epoch: 2}
	for _, kind := range []string{"worker", "reuse", "integration"} {
		for _, status := range []string{"done", "unknown"} {
			a := &Attempt{ID: uid(), Task: "a", Kind: kind, Status: status, Node: "local", Result: Result{Passed: true, Hash: h, Files: []string{"a"}, Patch: "private"}}
			r.Attempts = []*Attempt{a}
			view := scopedSnapshot(&Grant{Client: "studio"}, runSnapshot{Run: r})["attempts"].([]object)[0]["result"].(object)
			if (view["sha256"] == h) != (kind != "integration" && status == "done") || view["patch"] != nil {
				t.Fatalf("%s %s: %v", kind, status, view)
			}
		}
	}
}
