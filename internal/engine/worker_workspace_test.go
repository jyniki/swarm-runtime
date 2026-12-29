package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockedWorktreeCannotReportSuccess(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	r := &Run{ID: uid(), Path: repo, Request: Request{Project: "sample", Base: base}}
	a := &Attempt{ID: uid(), Node: "local"}
	must(t, os.MkdirAll(attemptDir(r, a), 0700))
	c.Actions["lock"] = []string{"sh", "-ec", `printf first > a
        git worktree lock .`}
	result, err := localWorker(ctx, c, r, task("edit", "lock", "a"), a, nil)
	if err == nil || result.Passed || result.Hash == "" {
		t.Fatalf("expected cleanup failure after candidate creation: %+v, %v", result, err)
	}
	dir := filepath.Join(c.Worktrees, "swarm-"+a.ID, r.Request.Project)
	_, err = g(ctx, repo, "worktree", "unlock", dir)
	must(t, err)
	must(t, removeWT(r, dir))
	status, err := g(ctx, repo, "status", "--porcelain")
	must(t, err)
	if status != "" {
		t.Fatal("source checkout changed", status)
	}
}
