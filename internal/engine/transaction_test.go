package engine

import (
	"database/sql"
	"net/url"
	"path/filepath"
	"testing"
)

func fixtureDB(t *testing.T) *sql.DB {
	t.Helper()
	uri := url.URL{Scheme: "file", Path: filepath.Join(home(), "state.db"), RawQuery: "mode=rw&_pragma=busy_timeout%285000%29"}
	db, err := sql.Open("sqlite", uri.String())
	must(t, err)
	t.Cleanup(func() { must(t, db.Close()) })
	return db
}

func TestFailedCreationRollsBackEveryProjection(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	defer en.store.close()
	q.Source, q.Reference = "studio", "chat"
	const key = "atomic-creation"
	binding := &sessionBinding{op: "new", event: "first"}
	db := fixtureDB(t)
	_, err = db.Exec(`CREATE TRIGGER reject_creation BEFORE INSERT ON events WHEN NEW.type='created' BEGIN SELECT RAISE(ABORT,'created failed'); END`)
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
		must(t, db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		if n != 0 {
			t.Fatalf("%s: %d leaked rows", table, n)
		}
	}
	_, err = db.Exec(`DROP TRIGGER reject_creation`)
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
		must(t, db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		if n != 1 {
			t.Fatalf("%s: expected one row, got %d", table, n)
		}
	}
}
