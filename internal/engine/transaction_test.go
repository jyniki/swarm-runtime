package engine

import "testing"

func TestFailedCreationRollsBackEveryProjection(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	q.Source, q.Reference = "studio", "chat"
	const key = "atomic-creation"
	binding := &sessionBinding{op: "new", event: "first"}
	_, err = en.store.db.Exec(`CREATE TEMP TRIGGER reject_creation BEFORE INSERT ON events WHEN NEW.type='created' BEGIN SELECT RAISE(ABORT,'created failed'); END`)
	must(t, err)
	create := func() (*Run, error) {
		en.mu.Lock()
		defer en.mu.Unlock()
		return en.createLocked(t.Context(), q, key, binding)
	}
	if _, err = create(); err == nil {
		t.Fatal("expected failure at final event")
	}
	for _, table := range []string{"runs", "events", "commands", "sessions", "session_history", "session_actions", "links", "goals", "turns"} {
		var n int
		must(t, en.store.db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		if n != 0 {
			t.Fatalf("%s: %d leaked rows", table, n)
		}
	}
	_, err = en.store.db.Exec(`DROP TRIGGER reject_creation`)
	must(t, err)
	first, err := create()
	must(t, err)
	replay, err := create()
	must(t, err)
	if replay.ID != first.ID {
		t.Fatal("same key created another run")
	}
	for _, table := range []string{"runs", "commands", "sessions", "session_history", "session_actions", "links", "goals", "turns"} {
		var n int
		must(t, en.store.db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		if n != 1 {
			t.Fatalf("%s: expected one row, got %d", table, n)
		}
	}
}
