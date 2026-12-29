package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
)

func TestDurableReceiptRecovery(t *testing.T) {
	for _, scenario := range []string{"verified", "missing-engine", "missing-checkpoint", "invalid-checkpoint", "stale-epoch", "node-mismatch", "corrupt-content", "missing-evidence", "scope-expansion"} {
		t.Run(scenario, func(t *testing.T) {
			c, _ := fixture(t)
			en, e := engine(c)
			must(t, e)
			r, e := en.create(context.Background(), makeRun(task("work", "one", "a")), uid())
			must(t, e)
			a := &Attempt{ID: uid(), Task: "work", Node: "local", Kind: "worker", Epoch: r.Epoch, Revision: r.Revision, Started: now(), Status: "running"}
			r.State = "running"
			input, err := r.workerInput(r.Tasks[0], a)
			must(t, err)
			a.ContextHash = input.hash
			r.Attempts = []*Attempt{a}
			must(t, en.store.record(r, "attempt.started", a))
			dir := attemptDir(r, a)
			must(t, os.MkdirAll(dir, 0700))
			file := filepath.Join(dir, "candidate.patch")
			b := []byte("example integrity payload\n")
			must(t, atomicFile(file, b))
			saved := *a
			saved.Ended = now()
			saved.Status = "done"
			saved.Result = Result{Engine: "git", Passed: true, Patch: file, Hash: digest(b), Files: []string{"a"}}
			switch scenario {
			case "missing-engine":
				saved.Result.Engine = ""
			case "missing-checkpoint":
				saved.Result.Engine = "layerfs"
			case "invalid-checkpoint":
				saved.Result.Engine = "layerfs"
				saved.Result.Checkpoint = "not-an-id"
			case "stale-epoch":
				saved.Epoch++
			case "node-mismatch":
				saved.Node = "other"
			case "corrupt-content":
				must(t, atomicFile(file, []byte("changed")))
			case "missing-evidence":
				saved.Result.Passed = false
			case "scope-expansion":
				saved.Result.Files = []string{"outside"}
			}
			must(t, atomicFile(filepath.Join(dir, "receipt.json"), jsonBytes(saved)))
			en.store.close()
			for range 2 {
				en, e = engine(c)
				must(t, e)
				r, e = en.store.get(r.ID)
				must(t, e)
				if len(r.Attempts) != 1 {
					t.Fatal("unexpected replay")
				}
				if scenario == "verified" {
					if r.Attempts[0].Status != "done" || r.State != "running" {
						t.Fatalf("valid receipt lost: %v", r.Reason)
					}
				} else if r.State != "blocked" || r.Attempts[0].Status != "unknown" {
					t.Fatalf("corrupt receipt accepted: %+v", r.Attempts[0])
				}
				events, e := en.store.db.Events(r.ID, 0)
				must(t, e)
				num := 0
				for _, ev := range events {
					if ev.Type == "recovered" {
						num++
					}
				}
				if num != 1 {
					t.Fatalf("expected one recovery event, got %d", num)
				}
				en.store.close()
			}
		})
	}
}
func TestAccountingFailureRetriesReceiptOnly(t *testing.T) {
	c, _ := fixture(t)
	en, e := engine(c)
	must(t, e)
	defer en.store.close()
	r, e := en.create(context.Background(), makeRun(task("read", "noop")), uid())
	must(t, e)
	a := &Attempt{ID: uid(), Task: "read", Node: "local", Kind: "worker", Epoch: 1, Revision: 1, Started: now(), Status: "running"}
	r.State = "running"
	input, err := r.workerInput(r.Tasks[0], a)
	must(t, err)
	a.ContextHash = input.hash
	r.Attempts = []*Attempt{a}
	must(t, en.store.record(r, "attempt.started", a))
	dir := attemptDir(r, a)
	must(t, os.MkdirAll(dir, 0700))
	x := *a
	x.Status = "done"
	x.Ended = now()
	x.Result.Engine = "git"
	x.Result.Passed = true
	must(t, atomicFile(filepath.Join(dir, "receipt.json"), jsonBytes(x)))
	// A synthetic database fault simulates the interval between durable receipt and SQLite commit.
	db := fixtureDB(t)
	_, e = db.Exec(`CREATE TRIGGER no_events BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, 'injected'); END`)
	must(t, e)
	en.finish(r.ID, &x)
	if !en.unrecorded[r.ID] {
		t.Fatal("failed accounting was dropped")
	}
	_, e = db.Exec(`DROP TRIGGER no_events`)
	must(t, e)
	en.repairUnrecorded()
	r, e = en.store.get(r.ID)
	must(t, e)
	if len(en.unrecorded) > 0 || len(r.Attempts) != 1 || r.Attempts[0].Status != "done" {
		t.Fatal("receipt was not accounted exactly once")
	}
}
func TestReadOnlyMaintenanceAndAdmission(t *testing.T) {
	c, _ := fixture(t)
	ctx := context.Background()
	t.Setenv("SWARM_MIN_FREE_BYTES", "9223372036854775807")
	en := start(t, c)
	r, e := en.create(ctx, makeRun(task("read", "noop")), uid())
	must(t, e)
	r = waitFor(t, en, r.ID, "blocked")
	if len(r.Attempts) != 0 || !strings.Contains(r.Reason, "insufficient free") {
		t.Fatalf("admission failed: %s", r.Reason)
	}
	if _, e = en.command(r.ID, Command{Op: "resume", Epoch: 1, Revision: 1}, uid()); e == nil {
		t.Fatal("resumed while disk guard still active")
	}
	t.Setenv("SWARM_MIN_FREE_BYTES", "0")
	_, e = en.command(r.ID, Command{Op: "resume", Epoch: 1, Revision: 1}, uid())
	must(t, e)
	waitFor(t, en, r.ID, "awaiting_review")
	normal, e := en.create(ctx, makeRun(task("edit", "one", "a")), uid())
	must(t, e)
	normal = waitFor(t, en, normal.ID, "awaiting_review")
	events, e := en.store.db.Events(normal.ID, 0)
	must(t, e)
	p, e := inspectMaintenance(ctx, c, "preview", normal.ID)
	must(t, e)
	if !p.ReadOnly || len(p.Attempts) != 2 || p.Attempts[1].Disposition != "protect-delivery" || p.Attempts[1].Lease != "closed" {
		t.Fatalf("bad preview %+v", p)
	}
	must(t, verifyDelivery(ctx, normal))
	after, e := en.store.db.Events(normal.ID, 0)
	must(t, e)
	if len(after) != len(events) {
		t.Fatal("read-only audit changed the event log")
	}
}
func TestNoDuplicateCandidateSelection(t *testing.T) {
	c, _ := fixture(t)
	en, e := engine(c)
	must(t, e)
	defer en.store.close()
	candidate := task("option", "one", "a")
	candidate.Candidate = "choice"
	r, e := en.create(context.Background(), makeRun(candidate), uid())
	must(t, e)
	r.State = "running"
	r.Request.Commander = "codex"
	r.Attempts = []*Attempt{{Task: "option", Revision: 1, Status: "done"}, {Task: "@selection", Revision: 1, Status: "running"}}
	for range 3 {
		must(t, en.step(r))
	}
	if len(r.Attempts) != 2 || len(en.live) != 0 {
		t.Fatal("candidate selection was relaunched while in flight")
	}
}
func TestLeaseExpirationCannotAuthorizeReplay(t *testing.T) {
	c, _ := fixture(t)
	en, e := engine(c)
	must(t, e)
	defer en.store.close()
	r, e := en.create(context.Background(), makeRun(task("read", "noop")), uid())
	must(t, e)
	a := &Attempt{ID: uid(), Node: "local", Task: "read", Kind: "worker", Epoch: 1, Revision: 1, Status: "running", Started: now()}
	r.State = "running"
	input, err := r.workerInput(r.Tasks[0], a)
	must(t, err)
	a.ContextHash = input.hash
	r.Attempts = []*Attempt{a}
	dir := attemptDir(r, a)
	must(t, os.MkdirAll(dir, 0700))
	lease := recovery.Lease{Run: r.ID, ID: a.ID, PID: os.Getpid(), Deadline: time.Now().Add(time.Hour), Node: a.Node, Epoch: 1, Revision: 1}
	lease.Beat = time.Now().UTC()
	lease.Expires = lease.Beat.Add(recovery.LeaseTTL)
	must(t, atomicFile(filepath.Join(dir, "lease.json"), jsonBytes(lease)))
	state, _ := leaseStatus(r, a, time.Now().Add(2*recovery.LeaseTTL))
	if state != "expired" {
		t.Fatal(state)
	}
	must(t, en.repair(r))
	if r.State != "blocked" || a.Status != "unknown" {
		t.Fatal("lease drove an unsafe retry")
	}
}
func TestManagedCommandRejectsOverdueJob(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), managedJob{}, true), 100*time.Millisecond)
	defer cancel()
	_, e := execute(ctx, t.TempDir(), baseEnv(), nil, "sh", "-c", "sleep 10")
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", e)
	}
}
func TestRecoveredIntegrationMustStillMatch(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	r, e := en.create(context.Background(), makeRun(task("a", "one", "a")), uid())
	must(t, e)
	r = waitFor(t, en, r.ID, "awaiting_review")
	a := r.latest("@integration")
	a.Status = "running"
	a.Result = Result{}
	r.Delivery = ""
	recovered, e := recoverAttempt(r, a, c)
	must(t, e)
	if a.Status != "running" || r.Delivery != "" {
		t.Fatal("audit changed run")
	}
	must(t, os.WriteFile(filepath.Join(recovered.Result.Path, "a"), []byte("changed after check"), 0600))
	if _, e = recoverAttempt(r, a, c); e == nil {
		t.Fatal("unverified delivery adopted after restart")
	}
}
