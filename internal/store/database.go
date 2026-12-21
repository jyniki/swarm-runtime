package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type Database struct {
	*sql.DB
	lock *os.File
}

func Open(dir string) (*Database, error) {
	f, e := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, fmt.Errorf("coordinator already active: %w", e)
	}
	db, e := sql.Open("sqlite", dbURI(dir, "mode=rw"))
	if e != nil {
		f.Close()
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &Database{db, f}
	_, e = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;`)
	if e != nil {
		s.Close()
		return nil, e
	}
	return s, nil
}

func (db *Database) Close() error { return errors.Join(db.DB.Close(), db.lock.Close()) }
