package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A delayed local stub makes the interleaving deterministic. No real SSH
// connection is possible. Only the first Git probe is gated during approval.
func slowProbe(t *testing.T, binary string, reply []byte) (func(), func()) {
	t.Helper()
	base := t.TempDir()
	tail := `cat "$base/response"`
	if binary == "git" {
		git, err := exec.LookPath("git")
		must(t, err)
		tail = `exec "` + git + `" "$@"`
	}
	must(t, os.WriteFile(filepath.Join(base, "response"), reply, 0600))
	must(t, os.WriteFile(filepath.Join(base, binary), []byte(`#!/bin/sh
base=${0%/*}
if [ ! -f "$base/open" ]; then
  echo probe >> "$base/entered"
  while [ ! -f "$base/open" ]; do sleep .02; done
fi
`+tail+"\n"), 0700))
	t.Setenv("PATH", base+":/usr/bin:/bin")
	wait := func() {
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat(filepath.Join(base, "entered")); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("probe never entered")
	}
	open := func() { must(t, os.WriteFile(filepath.Join(base, "open"), nil, 0600)) }
	return wait, open
}

func TestSlowCheckDoesNotBlockOtherRuns(t *testing.T) {
	for _, op := range []string{"recover", "approve"} {
		t.Run(op, func(t *testing.T) {
			c, _ := fixture(t)
			c.Nodes["offline"] = Node{Host: "offline", Slots: 1, Projects: []string{"sample"}}
			en, err := engine(c)
			must(t, err)
			defer en.store.close()
			create := func() *Run {
				r, e := en.create(context.Background(), makeRun(task("read", "noop")), uid())
				must(t, e)
				return r
			}
			other, r := create(), create()
			action := Command{Op: op, Epoch: 1, Revision: 1, Value: "accept"}
			var wait, open func()
			if op == "recover" {
				a := &Attempt{ID: uid(), Epoch: 1, Revision: 1, Node: "offline", Task: "read", Kind: "worker", Status: "unknown"}
				input, err := r.workerInput(r.Tasks[0], a)
				must(t, err)
				a.ContextHash = input.hash
				r.Attempts = []*Attempt{a}
				r.State = "blocked"
				action.Task = a.ID
				must(t, os.MkdirAll(attemptDir(r, a), 0700))
				raw := jsonBytes(dispatch{Protocol: Protocol, Version: Version, Instance: uid(), CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: a.ID, Run: r.ID, Task: r.Tasks[0], Project: r.Request.Project, Base: r.Request.Base, Origin: r.Origin})
				must(t, atomicFile(filepath.Join(attemptDir(r, a), "dispatch.json"), raw))
				wait, open = slowProbe(t, "ssh", jsonBytes(receipt{Protocol: Protocol, ID: a.ID, Fingerprint: digest(raw), Result: Result{Engine: "git", Passed: true}}))
			} else {
				r.State = "awaiting_review"
				r.Delivery = r.Path
				r.Attempts = []*Attempt{{ID: uid(), Kind: "integration", Task: "@integration", Status: "done", Revision: 1, Epoch: 1, Result: Result{Passed: true, Path: r.Delivery}}}
				wait, open = slowProbe(t, "git", nil)
			}
			defer open()
			must(t, en.store.record(r, "fixture", nil))
			send := func(id string, cmd Command) <-chan error {
				ch := make(chan error, 1)
				go func() { _, e := en.command(id, cmd, uid()); ch <- e }()
				return ch
			}
			current := send(r.ID, action)
			wait()
			fast := func(id string, cmd Command) {
				start := time.Now()
				ready := send(id, cmd)
				select {
				case err := <-ready:
					must(t, err)
					t.Logf("%s returned in %s while %s was blocked", cmd.Op, time.Since(start), op)
				case <-time.After(time.Second):
					open()
					<-ready
					<-current
					t.Fatal("unrelated operation blocked by slow check")
				}
			}
			fast(other.ID, Command{Op: "pause", Epoch: 1, Revision: 1})
			// Reconcile does not change epoch/revision. A guard using only these
			// two fields would silently overwrite the operator's intervening action.
			if op == "recover" {
				fast(r.ID, Command{Op: "reconcile", Epoch: 1, Revision: 1, Task: action.Task, Value: "confirmed-inactive"})
			} else {
				fast(r.ID, Command{Op: "cancel", Epoch: 1, Revision: 1})
			}
			open()
			if e := <-current; e == nil {
				t.Fatal("late response overwrote newer state")
			}
			final, e := en.store.get(r.ID)
			must(t, e)
			if op == "approve" && final.State != "cancelling" || op == "recover" && (final.State != "blocked" || final.Attempts[0].Status != "failed") {
				t.Fatal(final.State, final.Attempts)
			}
		})
	}
}

func TestConcurrentAdmissionAndCancelledFollower(t *testing.T) {
	c, _ := fixture(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	q := makeRun(task("read", "noop"))
	key := uid()
	existing, err := en.create(t.Context(), q, uid())
	must(t, err)
	wait, open := slowProbe(t, "git", nil)
	defer open()
	type outcome struct {
		run *Run
		err error
	}
	start := func(ctx context.Context, q Request) <-chan outcome {
		out := make(chan outcome, 1)
		go func() { r, e := en.create(ctx, q, key); out <- outcome{r, e} }()
		return out
	}
	first := start(t.Context(), q)
	wait()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	timed := start(ctx, q)
	second := start(t.Context(), q)
	conflicting := q
	conflicting.Goal = "different"
	conflict := start(t.Context(), conflicting)
	select {
	case x := <-timed:
		if x.err != context.DeadlineExceeded {
			t.Fatalf("cancelled follower: %v", x.err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiting client held up by Git")
	}
	if x := <-conflict; x.err == nil {
		t.Fatal("conflicting request accepted")
	}
	_, err = en.command(existing.ID, Command{Op: "pause", Epoch: 1, Revision: 1}, uid())
	must(t, err)
	open()
	a, b := <-first, <-second
	must(t, a.err)
	must(t, b.err)
	if a.run.ID != b.run.ID {
		t.Fatal("double dispatch")
	}
	ids, err := en.store.db.IDs(false)
	must(t, err)
	if len(ids) != 2 {
		t.Fatal(ids)
	}
}
