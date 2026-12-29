package engine

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/workspace"
)

// Opt-in: replay exactly the same single-file edit on a synthetic dependency
// tree. Measure the entire local Worker, including checkpoint and teardown.
func TestLayerFSProjectionCost(t *testing.T) {
	if os.Getenv("SWARM_TEST_LAYERFS") != "1" || os.Getenv("SWARM_MEASURE_LAYERFS") != "1" {
		t.Skip("set SWARM_TEST_LAYERFS=1 SWARM_MEASURE_LAYERFS=1")
	}
	c, repo := fixture(t)
	ctx := t.Context()
	files := filepath.Join(repo, "deps")
	must(t, os.Mkdir(files, 0700))
	data := make([]byte, 8<<20)
	_, err := rand.New(rand.NewSource(42)).Read(data)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(files, "payload"), data, 0600))
	for i := range 512 {
		must(t, os.WriteFile(filepath.Join(files, fmt.Sprintf("unit-%04d", i)), data[i<<13:(i+1)<<13], 0600))
	}
	_, err = g(ctx, repo, "add", "--", "deps")
	must(t, err)
	_, err = g(ctx, repo, "-c", "user.name=fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "synthetic dependencies")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	r := &Run{ID: uid(), Path: repo, Request: Request{Project: "sample", Base: base}}
	t.Cleanup(func() { retireFixtureDaemon(t, filepath.Join(runDir(r.ID), "lf")) })
	var hash string
	for i := range 4 {
		for _, workspace := range []string{"git", "layerfs"} {
			c.Workspace = workspace
			a := &Attempt{ID: uid(), Node: "local"}
			must(t, os.MkdirAll(attemptDir(r, a), 0700))
			start := time.Now()
			res, err := localWorker(ctx, c, r, task("edit", "one", "a"), a, nil)
			elapsed := time.Since(start)
			must(t, err)
			if hash == "" {
				hash = res.Hash
			}
			if res.Hash == "" || res.Hash != hash || !res.Passed || (workspace == "layerfs" && res.Checkpoint == "") {
				t.Fatalf("invalid output: %+v", res)
			}
			t.Logf("round=%d backend=%s wall=%s hash=%s", i, workspace, elapsed.Round(time.Millisecond), res.Hash)
		}
	}
}

// Exercise the index projection even on CI hosts without a LayerFS driver.
func TestDetachedProjection(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	r := &Run{ID: uid(), Path: repo, Request: Request{Project: "sample", Base: base}}
	dir, err := worktree(ctx, c, r, &Attempt{ID: uid()})
	must(t, err)
	defer func() { must(t, removeWT(r, dir)) }()
	tree, err := g(ctx, dir, "write-tree")
	must(t, err)
	output := t.TempDir()
	must(t, workspace.CopyTree(dir, output))
	must(t, os.WriteFile(filepath.Join(output, "start"), []byte("edit\n"), 0600))
	must(t, os.WriteFile(filepath.Join(output, "extra"), []byte("new"), 0600))
	if _, _, err := diff(ctx, dir, output, tree, []string{"start"}); err == nil || !strings.Contains(err.Error(), "outside task scope") {
		t.Fatal("missed out-of-scope new file", err)
	}
	must(t, os.Remove(filepath.Join(output, "extra")))
	delta, b, err := diff(ctx, dir, output, tree, []string{"start"})
	must(t, err)
	if !slices.Equal(delta.Files, []string{"start"}) || !bytes.Contains(b, []byte("+edit")) {
		t.Fatal("same-length replacement lost")
	}
	for _, p := range []string{repo, dir} {
		original, err := os.ReadFile(filepath.Join(p, "start"))
		must(t, err)
		if string(original) != "base\n" {
			t.Fatal("projection overwrote checkout")
		}
	}
	mainStatus, err := g(ctx, repo, "status", "--porcelain")
	must(t, err)
	if mainStatus != "" {
		t.Fatal("main index changed", mainStatus)
	}
	must(t, os.Symlink("../outside", filepath.Join(output, "external")))
	if _, _, err := diff(ctx, dir, output, tree, []string{"start", "external"}); err == nil || !strings.Contains(err.Error(), "symlink rejected") {
		t.Fatal("external link accepted", err)
	}
	must(t, os.Remove(filepath.Join(output, "external")))
	must(t, os.Mkdir(filepath.Join(output, ".git"), 0700))
	if _, _, err := diff(ctx, dir, output, tree, []string{"start"}); err == nil || !strings.Contains(err.Error(), "metadata") {
		t.Fatal("unexpected metadata accepted", err)
	}
}

func TestLayerFSProjectionParity(t *testing.T) {
	if os.Getenv("SWARM_TEST_LAYERFS") != "1" {
		t.Skip("set SWARM_TEST_LAYERFS=1 on supported hosts")
	}
	c, repo := fixture(t)
	ctx := t.Context()
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	// The second task must be diffed against its dependency, not the Run base.
	c.Actions["seed"] = []string{"sh", "-ec", `printf original > old; printf discarded > removed; printf preserved > mode; printf unmodified > keep`}
	c.Actions["edit"] = []string{"sh", "-ec", `mv old renamed; rm removed; chmod +x mode; printf '\000\001\377' > blob; ln -s blob link; printf 'edit\n' > start`}
	seed := task("seed", "seed", "old", "removed", "mode", "keep")
	edit := task("edit", "edit", "old", "renamed", "removed", "mode", "blob", "link", "start")
	edit.Depends = []string{"seed"}
	r := &Run{ID: uid(), Path: repo, Request: Request{Project: "sample", Base: base}, Tasks: []Task{seed, edit}}
	t.Cleanup(func() { retireFixtureDaemon(t, filepath.Join(runDir(r.ID), "lf")) })
	run := func(job Task) (*Attempt, error) {
		a := &Attempt{ID: uid(), Node: "local", Task: job.ID}
		must(t, os.MkdirAll(attemptDir(r, a), 0700))
		res, err := localWorker(ctx, c, r, job, a, nil)
		a.Result = res
		if err == nil {
			a.Status = "done"
		}
		return a, err
	}
	first, err := run(seed)
	must(t, err)
	r.Attempts = append(r.Attempts, first)
	expected, err := run(edit)
	must(t, err)
	c.Workspace = "layerfs"
	actual, err := run(edit)
	must(t, err)
	if expected.Result.Hash != actual.Result.Hash || actual.Result.Checkpoint == "" || !slices.Equal(actual.Result.Files, []string{"blob", "link", "mode", "old", "removed", "renamed", "start"}) {
		t.Fatalf("git=%+v, layerfs=%+v", expected.Result, actual.Result)
	}
	r.Attempts = append(r.Attempts, actual)
	c.Checks["check-projection"] = []string{"sh", "-ec", `test ! -e old; test ! -e removed; test "$(cat renamed)" = original; test -x mode; test "$(cat keep)" = unmodified; test "$(cat start)" = edit; test "$(readlink link)" = blob; printf '\000\001\377' | cmp - blob`}
	r.Request.Checks = []string{"check-projection"}
	integration := &Attempt{ID: uid()}
	must(t, os.MkdirAll(attemptDir(r, integration), 0700))
	delivery, err := integrate(ctx, c, r, integration)
	if delivery.Path != "" {
		defer func() { must(t, removeWT(r, delivery.Path)) }()
	}
	must(t, err)
	restricted := edit
	restricted.Write = []string{"blob", "link", "mode", "renamed", "start"}
	denied, err := run(restricted)
	if err == nil || !strings.Contains(err.Error(), "outside task scope") || denied.Result.Passed || denied.Result.Patch != "" || denied.Result.Checkpoint != "" {
		t.Fatal("out-of-scope deletion published", err)
	}
	state, err := g(ctx, repo, "status", "--porcelain")
	must(t, err)
	if state != "" {
		t.Fatal("main checkout changed", state)
	}
}
