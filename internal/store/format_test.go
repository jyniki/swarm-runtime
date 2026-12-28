package store

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestRejectPreviousEvidenceWithoutChangingState(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir, "instance"); err != nil {
		t.Fatal(err)
	}
	if err := Validate(dir, "instance"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbURI(dir, "mode=rw"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE installation SET evidence='swarm/4'"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		data, e := os.ReadFile(filepath.Join(dir, "state.db"))
		if e != nil {
			t.Fatal(e)
		}
		return data
	}
	before := read()
	if Validate(dir, "instance") == nil || !bytes.Equal(before, read()) {
		t.Fatal("previous evidence accepted or rewritten")
	}
}
