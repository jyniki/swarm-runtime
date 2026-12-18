package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type Store struct {
	db   *sql.DB
	file *os.File
}
type Event struct {
	Seq  int64  `json:"seq"`
	Run  string `json:"run_id"`
	Time string `json:"time"`
	Type string `json:"type"`
	Data any    `json:"data"`
}

func openStore() (*Store, error) {
	f, e := os.OpenFile(filepath.Join(home(), "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, fmt.Errorf("coordinator already active: %w", e)
	}
	db, e := sql.Open("sqlite", filepath.Join(home(), "state.db"))
	if e != nil {
		f.Close()
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &Store{db, f}
	_, e = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS runs(id TEXT PRIMARY KEY, state TEXT NOT NULL, updated TEXT NOT NULL, body BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY AUTOINCREMENT,run TEXT NOT NULL, time TEXT NOT NULL, type TEXT NOT NULL, data BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS events_run ON events(run,seq);
 CREATE TABLE IF NOT EXISTS commands(key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, run TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS sessions(ref TEXT PRIMARY KEY,run TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS session_history(seq INTEGER PRIMARY KEY AUTOINCREMENT,ref TEXT NOT NULL,run TEXT NOT NULL,UNIQUE(ref,run));
 INSERT OR IGNORE INTO session_history(ref,run) SELECT ref,run FROM sessions;
 CREATE TABLE IF NOT EXISTS session_actions(ref TEXT NOT NULL,event TEXT NOT NULL,op TEXT NOT NULL,run TEXT NOT NULL,PRIMARY KEY(ref,event));
 CREATE TABLE IF NOT EXISTS links(source TEXT, ref TEXT,run TEXT NOT NULL,PRIMARY KEY(source,ref,run));`)
	if e != nil {
		s.close()
		return nil, e
	}
	return s, nil
}
func (s *Store) close() { s.db.Close(); s.file.Close() }
func (s *Store) get(id string) (*Run, error) {
	var b []byte
	if e := s.db.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(&b); e != nil {
		return nil, e
	}
	var r Run
	return &r, json.Unmarshal(b, &r)
}
func (s *Store) ids(active bool) ([]string, error) {
	q := "SELECT id FROM runs"
	if active {
		q += " WHERE state IN ('queued','running','cancelling','pausing','switching','revising')"
	}
	q += " ORDER BY updated"
	rows, e := s.db.Query(q)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if e = rows.Scan(&k); e != nil {
			return nil, e
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
func (s *Store) replay(key, hash string) (*Run, error) {
	if key == "" {
		return nil, errors.New("idempotency key required")
	}
	var h, id string
	e := s.db.QueryRow("SELECT fingerprint,run FROM commands WHERE key=?", key).Scan(&h, &id)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if h != hash {
		return nil, errors.New("idempotency key reused for different input")
	}
	return s.get(id)
}
func (s *Store) save(r *Run, kind string, data any, key, fp, source, ref string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r.Updated = now()
	if key != "" {
		if _, e = tx.Exec("INSERT INTO commands VALUES(?,?,?)", key, fp, r.ID); e != nil {
			return e
		}
	}
	if source != "" && ref != "" {
		if _, e = tx.Exec("INSERT OR IGNORE INTO links VALUES(?,?,?)", source, ref, r.ID); e != nil {
			return e
		}
	}
	if strings.HasPrefix(key, "session:start:") || strings.HasPrefix(key, "session:new:") {
		op, event := "start", ""
		if strings.HasPrefix(key, "session:new:") {
			op = "new"
			event = strings.TrimPrefix(key, "session:new:"+ref+":")
		}
		if e = bindTx(tx, ref, source, r.ID, op, event); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO runs VALUES(?,?,?,?)", r.ID, r.State, r.Updated, jsonBytes(r)); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT INTO events(run,time,type,data) VALUES(?,?,?,?)", r.ID, r.Updated, kind, jsonBytes(data)); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) record(r *Run, k string, d any) error { return s.save(r, k, d, "", "", "", "") }

// Sequence numbers are global. A different run's cursor can silently hide
// events, even if it is below this run's current high-water mark.
func (s *Store) checkCursor(id string, seq int64) error {
	if seq == 0 {
		return nil
	}
	var ok bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM events WHERE run=? AND seq=?)", id, seq).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("cursor does not belong to this run; refresh from 0")
	}
	return nil
}

func (s *Store) events(id string, after int64) ([]Event, error) {
	rows, e := s.db.Query("SELECT seq,run,time,type,data FROM events WHERE run=? AND seq>? ORDER BY seq LIMIT 256", id, after)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var v Event
		var b []byte
		if e = rows.Scan(&v.Seq, &v.Run, &v.Time, &v.Type, &b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &v.Data); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
