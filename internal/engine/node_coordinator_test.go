package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCoordinatorFencesAndPreservesLedger(t *testing.T) {
	c, _ := fixture(t)
	must(t, atomicFile(ownerPath(), jsonBytes(coordinatorOwner{Protocol, c.Instance, "local", 1})))
	claim, err := claimOwner(c, nil)
	must(t, err)
	if _, err := claimOwner(c, nil); err == nil {
		t.Fatal("double ownership")
	}
	transfer := func(owner, generation, target string) error {
		return coordinatorCLI(t.Context(), c, []string{"transfer", owner, generation, target})
	}
	if err := transfer("local", "1", "standby"); err == nil {
		t.Fatal("transferred active lease")
	}
	claim.release()
	en, err := engine(c)
	must(t, err)
	q := makeRun(task("read", "noop"))
	q.Policy = &GoalPolicy{Autonomy: "L0"}
	r, err := en.create(t.Context(), q, "first")
	must(t, err)
	r.State = "paused"
	r.Goal.AttemptsUsed = 3
	r.Attempts = []*Attempt{{ID: uid(), Task: "read", Kind: "worker", Node: "local", Status: "unknown", Revision: r.Revision, Epoch: r.Epoch}}
	must(t, en.store.record(r, "state", nil))
	en.store.close()
	if err := transfer("local", "1", "standby"); err == nil {
		t.Fatal("unresolved attempt transferred")
	}
	store, err := openStore()
	must(t, err)
	r.Attempts[0].Status = "failed"
	must(t, store.record(r, "state", nil))
	store.close()
	must(t, transfer("local", "1", "standby"))
	if _, err := claimOwner(c, nil); err == nil {
		t.Fatal("stale owner restarted")
	}
	if err := transfer("local", "1", "other"); err == nil {
		t.Fatal("stale handoff replayed")
	}
	claim, err = claimOwner(c, []string{"standby", "2"})
	must(t, err)
	en, err = engine(c)
	must(t, err)
	restored, err := en.store.get(r.ID)
	must(t, err)
	if restored.Goal.AttemptsUsed != 3 || restored.Goal.ID != r.Goal.ID || restored.State != "paused" {
		t.Fatal("ledger lost on handoff")
	}
	en.store.close()
	claim.release()
	must(t, transfer("standby", "2", "local"))
	if _, err := claimOwner(c, nil); err == nil {
		t.Fatal("stale local generation accepted")
	}
	claim, err = claimOwner(c, []string{"local", "3"})
	must(t, err)
	claim.release()
}

func TestUnknownPushConfirmedOnlyByExactRef(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	hub := filepath.Join(filepath.Dir(repo), "hub.git")
	_, err := g(ctx, repo, "init", "--bare", "-q", hub)
	must(t, err)
	_, err = g(ctx, repo, "remote", "add", "hub", hub)
	must(t, err)
	_, err = g(ctx, repo, "remote", "add", "origin", "https://example.invalid/receipt")
	must(t, err)
	c.Publish = map[string]string{"sample": "hub"}
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	job := dispatch{Protocol: Protocol, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: uid(), Run: uid(), Project: "sample", Origin: origin(ctx, repo), Base: base, Task: task("write", "one", "a"), Timeout: 30, Requests: 1}
	raw := jsonBytes(job)
	out, err := node(ctx, c, raw, false)
	must(t, err)
	if out.Error != "" || out.Result.Commit == "" {
		t.Fatal(out.Error)
	}
	out.Error = "publication unconfirmed; inspect " + out.Result.GitRef + " before retry"
	file := filepath.Join(home(), "node-jobs", job.ID, "receipt.json")
	must(t, atomicFile(file, jsonBytes(out)))
	confirmed, err := node(ctx, c, raw, true)
	must(t, err)
	if confirmed.Error != "" || confirmed.Result.Commit != out.Result.Commit {
		t.Fatal("unconfirmed receipt")
	}
	// A third-party update means the old receipt can no longer attest publication.
	_, err = g(ctx, hub, "update-ref", out.Result.GitRef, base, out.Result.Commit)
	must(t, err)
	if _, err = node(ctx, c, raw, true); err == nil {
		t.Fatal("accepted overwritten candidate ref")
	}
	saved, err := os.ReadFile(file)
	must(t, err)
	if string(saved) != string(jsonBytes(out)) {
		t.Fatal("recovery rewrote original evidence")
	}
}
