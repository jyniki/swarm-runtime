package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCandidateChannelIsolation(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	gitAt := func(t *testing.T, path string, args ...string) string {
		t.Helper()
		out, err := g(ctx, path, args...)
		must(t, err)
		return out
	}
	hub := filepath.Join(filepath.Dir(repo), "hub.git")
	gitAt(t, repo, "init", "--bare", "-q", hub)
	gitAt(t, repo, "remote", "add", "hub", hub)
	gitAt(t, repo, "remote", "add", "origin", "https://example.invalid/demo")
	gitAt(t, repo, "config", "push.followTags", "true")
	gitAt(t, repo, "-c", "user.name=Demo", "-c", "user.email=demo@example.invalid", "tag", "-a", "private", "-m", "local tag")
	c.Publish = map[string]string{"sample": "hub"}
	job := dispatch{Protocol: Protocol, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: uid(), Run: uid(), Project: "sample", Origin: origin(ctx, repo), Base: gitAt(t, repo, "rev-parse", "HEAD"), Task: task("write", "one", "a"), Timeout: 30}
	out, err := node(ctx, c, jsonBytes(job), false)
	must(t, err)
	if out.Error != "" {
		t.Fatal(out.Error)
	}
	t.Run("no incidental tags", func(t *testing.T) {
		if refs := gitAt(t, hub, "for-each-ref", "--format=%(refname)"); refs != out.Result.GitRef {
			t.Fatalf("unexpected refs: %q", refs)
		}
	})
	r := &Run{ID: job.Run, Path: repo, Tasks: []Task{job.Task}, Request: Request{Project: job.Project, Base: job.Base}}
	a := &Attempt{ID: job.ID, Task: job.Task.ID}
	must(t, os.MkdirAll(attemptDir(r, a), 0700))
	n := Node{Fetch: map[string]string{"sample": "hub"}}
	t.Run("receipt files disagree", func(t *testing.T) {
		bad := out.Result
		bad.Files = []string{"other"}
		if receiveCandidate(ctx, n, r, a, &bad) == nil || bad.Patch != "" {
			t.Fatal("accepted inconsistent receipt")
		}
	})
	t.Run("multiple push destinations", func(t *testing.T) {
		other := filepath.Join(filepath.Dir(repo), "other.git")
		gitAt(t, repo, "init", "--bare", "-q", other)
		gitAt(t, repo, "remote", "set-url", "--add", "--push", "hub", hub)
		defer gitAt(t, repo, "config", "--unset-all", "remote.hub.pushurl")
		gitAt(t, repo, "remote", "set-url", "--add", "--push", "hub", other)
		q := probeRequest{Protocol: Protocol, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", Version: Version, Nonce: uid(), Project: job.Project, Base: job.Base, Origin: job.Origin, Write: true}
		report, err := probeNode(ctx, c, jsonBytes(q))
		must(t, err)
		if report.Error == "" || report.Write {
			t.Fatal("multi-destination preflight succeeded")
		}
		retry := job
		retry.ID = uid()
		second, err := node(ctx, c, jsonBytes(retry), false)
		must(t, err)
		if second.Error == "" || gitAt(t, other, "for-each-ref") != "" || gitAt(t, hub, "for-each-ref", "--format=%(refname)", "refs/swarm") != out.Result.GitRef {
			t.Fatal("multi-destination push did not fail closed")
		}
	})
	t.Run("worker changed push destination", func(t *testing.T) {
		other := filepath.Join(filepath.Dir(repo), "changed.git")
		gitAt(t, repo, "init", "--bare", "-q", other)
		c.Actions["redirect"] = []string{"sh", "-c", `git remote set-url --push hub "$1" && printf first > a`, "sh", other}
		changed := job
		changed.ID = uid()
		changed.Task.Action = "redirect"
		result, err := node(ctx, c, jsonBytes(changed), false)
		must(t, err)
		if gitAt(t, repo, "remote", "get-url", "--push", "hub") != other || result.Error == "" || gitAt(t, other, "for-each-ref") != "" {
			t.Fatal("candidate published despite destination changing during execution")
		}
	})
	t.Run("local replacement cannot disguise wrong parent", func(t *testing.T) {
		bad := out.Result
		bad.Commit = gitAt(t, repo, "-c", "user.name=Demo", "-c", "user.email=demo@example.invalid", "commit-tree", gitAt(t, repo, "rev-parse", bad.Commit+"^{tree}"), "-m", "no parent")
		gitAt(t, repo, "push", "--no-follow-tags", "--force-with-lease="+bad.GitRef+":"+out.Result.Commit, hub, bad.Commit+":"+bad.GitRef)
		gitAt(t, repo, "replace", bad.Commit, out.Result.Commit)
		if err := receiveCandidate(ctx, n, r, a, &bad); err == nil || !strings.Contains(err.Error(), "not based on run SHA") {
			t.Fatalf("wrong parent not detected: %v", err)
		}
	})
}

func TestScopedCandidateEvidence(t *testing.T) {
	a := &Attempt{ID: uid(), Kind: "worker", Node: "peer", Status: "done", Result: Result{
		Passed: true, Commit: strings.Repeat("b", 40), Patch: "/private/attempt.patch", Path: "/private/tree",
	}}
	r := &Run{Attempts: []*Attempt{a}}
	a.Result.GitRef = candidateRef(r, a)
	project := func() object {
		return scopedSnapshot(&Grant{Client: "studio"}, runSnapshot{Run: r})["attempts"].([]object)[0]["result"].(object)
	}
	if got := project(); got["commit"] != a.Result.Commit || got["git_ref"] != a.Result.GitRef || got["patch"] != nil || got["path"] != nil {
		t.Fatal("candidate not projected safely")
	}
	for _, status := range []string{"unknown", "failed", "running", "superseded"} {
		a.Status = status
		if got := project(); got["commit"] != nil || got["git_ref"] != nil {
			t.Fatalf("%s exposed unverified candidate", status)
		}
	}
	a.Status = "done"
	a.Result.GitRef = "refs/swarm/candidates/another-attempt"
	if project()["commit"] != nil {
		t.Fatal("exposed another attempt's candidate")
	}
}

func TestRemoteWorkerReceiptMatchesRun(t *testing.T) {
	r := &Run{WorkerProtocol: "chat/completions", ModelPolicy: strings.Repeat("b", 64), WorkerModel: "demo/team/worker", Tasks: []Task{{ID: "read", Action: "jcode"}}}
	a := &Attempt{Task: "read"}
	row := Route{Model: r.WorkerModel, Agent: "jcode", Provider: "demo", Protocol: "chat/completions", Kind: "worker", PolicyFingerprint: r.ModelPolicy, Status: 200, Routed: r.WorkerModel, Served: "team/worker", Target: "low", Sent: "low", Reason: "bounded", Turn: 1, Effective: "unknown"}
	row.Issue = "none"
	row.Mapped, row.Reported, row.Source = "low", "unknown", "sent"
	check := func(rows ...Route) error {
		return receiveCandidate(t.Context(), Node{}, r, a, &Result{Passed: true, Routes: rows})
	}
	must(t, check(row))
	drift := row
	drift.Target, drift.Sent, drift.Mapped, drift.Reason = "high", "high", "high", "dependencies"
	if check(drift) == nil {
		t.Fatal("remote assessment differs from task")
	}
	r.Tasks[0].Depends = []string{"prior"}
	must(t, check(drift))
	r.Tasks[0].Depends = nil
	if check() == nil {
		t.Error("missing model evidence accepted")
	}
	for _, change := range []func(*Route){func(v *Route) { v.Served = "other/worker" }, func(v *Route) { v.PolicyFingerprint = "different" }, func(v *Route) { v.Kind = "controller" }, func(v *Route) { v.Routed = "other/team/worker" }, func(v *Route) { v.Model = "demo/other" }, func(v *Route) { v.Agent = "codex" }, func(v *Route) { v.Protocol = "responses" }, func(v *Route) { v.Provider = "other" }} {
		bad := row
		change(&bad)
		if check(row, bad) == nil {
			t.Errorf("accepted mismatching remote receipt %+v", bad)
		}
	}
}
