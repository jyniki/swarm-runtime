package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestExclusiveStateAndReadOnlyMismatch(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir, "first"); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	before := read()
	if Init(dir, "second") == nil || Validate(dir, "second") == nil {
		t.Fatal("accepted an unrelated instance")
	}
	if !bytes.Equal(before, read()) {
		t.Fatal("changed existing state")
	}
	if err := Validate(dir, "first"); err != nil {
		t.Fatal(err)
	}
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if another, err := Open(dir); err == nil {
		another.Close()
		t.Fatal("concurrent coordinator acquired lock")
	}
}
