package engine

import "testing"

func TestStudioStopRequiresQuiescentEngine(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	r, err := en.create(t.Context(), q, "initial")
	must(t, err)
	if en.stopIfIdle() {
		t.Fatal("stopped queued work")
	}
	r.State = "blocked"
	r.Attempts = append(r.Attempts, &Attempt{ID: uid(), Status: "unknown"})
	must(t, en.store.record(r, "fixture", nil))
	if en.stopIfIdle() {
		t.Fatal("stopped with an unresolved attempt")
	}
	r.Attempts = nil
	r.State = "paused"
	r.gate("@plan", "confirm plan")
	must(t, en.store.record(r, "fixture", nil))
	if en.stopIfIdle() {
		t.Fatal("stopped a paused run with a pending decision")
	}
	r.Goal.Decisions[0].Status = "approved"
	must(t, en.store.record(r, "fixture", nil))
	en.probes["pending"] = &pendingProbe{}
	if en.stopIfIdle() {
		t.Fatal("stopped during admission")
	}
	delete(en.probes, "pending")
	if !en.stopIfIdle() {
		t.Fatal("idle stop rejected")
	}
	if _, err := en.create(t.Context(), q, "late"); err == nil {
		t.Fatal("accepted work after idle stop")
	}
	ids, err := en.store.db.IDs(false)
	must(t, err)
	if len(ids) != 1 {
		t.Fatal("unexpected second run")
	}
}
