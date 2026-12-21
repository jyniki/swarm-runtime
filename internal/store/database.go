package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type Database struct {
	conn *sql.DB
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

func (db *Database) Close() error { return errors.Join(db.conn.Close(), db.lock.Close()) }

func Inspect(ctx context.Context, dir, filter string, check bool, visit func(string, []byte) error) (string, error) {
	db, err := sql.Open("sqlite", dbURI(dir, "mode=ro&_pragma=busy_timeout%285000%29"))
	if err != nil {
		return "", err
	}
	defer db.Close()
	var integrity string
	if check {
		if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&integrity); err != nil {
			return "", err
		}
	}
	rows, err := db.QueryContext(ctx, "SELECT id,body FROM runs WHERE ?='' OR id=? ORDER BY id", filter, filter)
	if err != nil {
		return integrity, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			return integrity, err
		}
		if err := visit(id, body); err != nil {
			return integrity, err
		}
	}
	return integrity, rows.Err()
}
