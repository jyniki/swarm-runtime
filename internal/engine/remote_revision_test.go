package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRevisionReplaysReceivedCandidateAcrossRestarts(t *testing.T) {
	c, q := goalDemo(t)
	c.Providers = idleProviders(t)
	repo := c.Projects[q.Project]
	hub := filepath.Join(filepath.Dir(repo), "hub.git")
	gitAt := func(path string, args ...string) string {
		t.Helper()
		out, err := g(t.Context(), path, args...)
		must(t, err)
		return out
	}
	gitAt(repo, "init", "--bare", "-q", hub)
	gitAt(repo, "remote", "add", "hub", hub)
	gitAt(repo, "remote", "add", "origin", "https://example.invalid/demo")
	c.Publish = map[string]string{q.Project: "hub"}
	c.Nodes["peer"] = Node{Projects: []string{q.Project}, Slots: 1, Fetch: c.Publish}
	c.Actions["report"] = []string{"sh", "-c", `cat combined > report`}
	for _, name := range []string{"one-note", "two-note", "three-note"} {
		c.Actions[name] = []string{"sh", "-c", "printf " + name + " > note"}
	}
	c.Checks["pair"] = []string{"sh", "-c", `test "$(cat a b)" = "$(cat report)" && test -s note`}
	q.Mode = "hybrid"
	q.Policy.Scope = []string{"a", "b", "combined", "report", "note"}
	q.Tasks = append(q.Tasks, task("report", "report", "report"), task("join", "join", "combined"), task("note", "one-note", "note"))
	q.Tasks[0].Node = "peer"
	q.Tasks[1].Node, q.Tasks[4].Node = "local", "local"
	q.Tasks[2].Depends = []string{"join"}
	q.Tasks[3].Depends = []string{"a", "b"}
	open := func() *Engine {
		t.Helper()
		en, err := engine(c)
		must(t, err)
		en.executors.controller = func(_ context.Context, _ Config, r *Run, a *Attempt) (Result, error) {
			res := Result{Passed: true, Text: "checked report and note"}
			if a.Kind == "plan" {
				res.Plan = slices.Clone(q.Tasks)
				if r.Revision > 1 {
					res.Preserve = []string{"a", "b", "report", "join", "note"}
					res.Plan[4].Action = map[int]string{2: "two-note", 3: "three-note", 4: "three-note"}[r.Revision]
				}
				if r.Revision == 4 {
					res.Plan[0].Action = "different"
				}
			}
			return res, nil
		}
		en.executors.remote = func(ctx context.Context, c Config, r *Run, task Task, a *Attempt, _ []string) (Result, error) {
			job := dispatch{Protocol: Protocol, CommanderAdapter: c.CommanderAdapter, WorkerAdapter: c.WorkerAdapter, ProviderProfile: c.ProviderProfile, ID: a.ID, Run: r.ID, Project: q.Project, Origin: r.Origin, Base: r.Request.Base, Task: task, Instructions: r.Instructions, Timeout: 30}
			raw := jsonBytes(job)
			out, err := node(ctx, c, raw, false)
			if err != nil {
				return Result{}, err
			}
			res, err := readNodeReceipt(job, raw, jsonBytes(out))
			if err == nil {
				err = receiveCandidate(ctx, c.Nodes[a.Node], r, a, &res)
			}
			return res, err
		}
		return en
	}
	en := open()
	defer func() { en.store.close() }()
	r, err := en.create(t.Context(), q, uid())
	must(t, err)
	r.Request.Commander, r.Tasks, r.Phase = "codex", nil, "plan"
	policy, err := checkRoutes(t.Context(), c)
	must(t, err)
	r.ModelPolicy = policy.Fingerprint
	var lastID, priorCheck, initialPatch string
	for revision, want := range [][]string{{"a", "b", "report", "join", "note"}, {"note"}, {"note"}, {"a", "report", "join"}} {
		if revision > 0 {
			r, err = en.command(r.ID, Command{Op: "message", Epoch: r.Epoch, Revision: r.Revision, Value: []string{"", "second note", "third note", "replace a"}[revision]}, uid())
			must(t, err)
		}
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
			if r.State == "ready" {
				break
			}
		}
		en.store.close()
		en = open()
		r, err = en.store.get(r.ID)
		must(t, err)
		must(t, r.validateAcceptance())
		must(t, r.verifyReusedInputs(artifacts(r)))
		check := r.latest("@integration").Checks["pair"]
		if r.Revision != revision+1 || r.Goal.Revision != revision+1 || check == priorCheck {
			t.Fatal("missing fresh revision or check receipt")
		}
		priorCheck = check
		var workers []string
		for _, task := range r.Tasks {
			if r.latest(task.ID).Kind == "worker" {
				workers = append(workers, task.ID)
			}
		}
		if !slices.Equal(workers, want) {
			t.Fatalf("revision %d: executed %v, want %v", r.Revision, workers, want)
		}
		a := r.latest("a")
		if a.Node != "peer" {
			t.Fatal("lost source node")
		}
		if a.Kind == "worker" {
			initialPatch = a.Result.Patch
			gitAt(hub, "update-ref", "-d", a.Result.GitRef, a.Result.Commit)
		} else if a.ReusedFrom != lastID || a.Result.Patch != initialPatch || a.Result.GitRef != "" || a.Result.Commit != "" || len(a.Result.Routes) > 0 {
			t.Fatal("replay did not retain exactly one source publication", a)
		}
		lastID = a.ID
		if revision == 2 {
			checkRemoteLineage(t, r)
		}
	}
	got, err := os.ReadFile(filepath.Join(r.Delivery, "report"))
	must(t, err)
	if string(got) != "alternatesecond" || gitAt(repo, "status", "--porcelain") != "" || gitAt(hub, "for-each-ref") != "" {
		t.Fatal("stale report, dirty checkout or unexpected publication", string(got))
	}
}

func checkRemoteLineage(t *testing.T, r *Run) {
	t.Helper()
	t.Run("missing patch invalidates consumers only", func(t *testing.T) {
		path := r.latest("a").Result.Patch
		must(t, os.Rename(path, path+".hold"))
		defer func() { must(t, os.Rename(path+".hold", path)) }()
		if keep := r.reusableSources(true); len(keep) != 1 || keep["b"] == nil {
			t.Fatalf("invalid reuse after missing candidate: %v", keep)
		}
	})
	t.Run("replaced upstream cannot retain consumers", func(t *testing.T) {
		var x Run
		must(t, json.Unmarshal(jsonBytes(r), &x))
		a := x.latest("a")
		a.Kind, a.ReusedFrom = "worker", ""
		if x.verifyReusedInputs(artifacts(&x)) == nil {
			t.Fatal("reused downstream despite upstream replacement")
		}
	})
	for name, mutate := range map[string]func(root, mid, leaf *Attempt){
		"wrong source node":  func(a, _, _ *Attempt) { a.Node = "other" },
		"different hop":      func(_, a, _ *Attempt) { a.Node = "local" },
		"altered commit":     func(a, _, _ *Attempt) { a.Result.Commit = strings.Repeat("b", 40) },
		"foreign ref":        func(a, _, _ *Attempt) { a.Result.GitRef += "-other" },
		"foreign path":       func(a, b, c *Attempt) { a.Result.Patch, b.Result.Patch, c.Result.Patch = "other", "other", "other" },
		"second publication": func(a, _, c *Attempt) { c.Result.Commit = a.Result.Commit },
		"changed context":    func(_, a, _ *Attempt) { a.ContextHash = digest([]byte("drift")) },
		"skip revision":      func(a, _, c *Attempt) { c.ReusedFrom = a.ID },
	} {
		t.Run(name, func(t *testing.T) {
			var x Run
			must(t, json.Unmarshal(jsonBytes(r), &x))
			var chain []*Attempt
			for _, a := range x.Attempts {
				if a.Task == "a" {
					chain = append(chain, a)
				}
			}
			mutate(chain[0], chain[1], chain[2])
			if x.validateAcceptance() == nil || x.verifyReusedInputs(artifacts(&x)) == nil {
				t.Fatal("unverified source accepted")
			}
		})
	}
}
