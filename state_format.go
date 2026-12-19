package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const schemaSQL = ` CREATE TABLE runs(id TEXT PRIMARY KEY, state TEXT NOT NULL, updated TEXT NOT NULL, body BLOB NOT NULL);
 CREATE TABLE events(seq INTEGER PRIMARY KEY AUTOINCREMENT,run TEXT NOT NULL, time TEXT NOT NULL, type TEXT NOT NULL, data BLOB NOT NULL);
 CREATE INDEX events_run ON events(run,seq);
 CREATE TABLE commands(key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, run TEXT NOT NULL, receipt BLOB NOT NULL);
 CREATE TABLE sessions(ref TEXT PRIMARY KEY,run TEXT NOT NULL);
 CREATE TABLE session_history(seq INTEGER PRIMARY KEY AUTOINCREMENT,ref TEXT NOT NULL,run TEXT NOT NULL,UNIQUE(ref,run));

 CREATE TABLE session_actions(ref TEXT NOT NULL,event TEXT NOT NULL,op TEXT NOT NULL,run TEXT NOT NULL,PRIMARY KEY(ref,event));
 CREATE TABLE links(source TEXT, ref TEXT,run TEXT NOT NULL,PRIMARY KEY(source,ref,run));
 CREATE TABLE goals(id TEXT PRIMARY KEY, run TEXT NOT NULL);
 CREATE TABLE installation(instance TEXT PRIMARY KEY, format TEXT NOT NULL, evidence TEXT NOT NULL);` + turnSchemaSQL + questionSchemaSQL

func validInstance(s string) bool     { return regexp.MustCompile(`^[a-f0-9]{24}$`).MatchString(s) }
func instanceFor(token string) string { return digest([]byte(token))[:24] }
func dbURI(opts string) string {
	u := url.URL{Scheme: "file", Path: filepath.Join(home(), "state.db"), RawQuery: opts}
	return u.String()
}
func initState(instance string) error {
	f, err := os.OpenFile(filepath.Join(home(), "state.db"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	f.Close()
	db, err := sql.Open("sqlite", dbURI("mode=rw"))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("PRAGMA user_version=3;" + schemaSQL); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO installation VALUES(?,?,?)", instance, Protocol, Protocol); err != nil {
		return err
	}
	return tx.Commit()
}

// Inspect the immutable installation header and schema without opening the WAL
// for writing, creating lock files, migrating rows or touching business data.
func validateState(instance string) error {
	bad := errors.New("state or evidence format mismatch: expected swarm/3 for this instance")
	info, err := os.Lstat(filepath.Join(home(), "state.db"))
	if err != nil || !info.Mode().IsRegular() {
		return bad
	}
	db, err := sql.Open("sqlite", dbURI("mode=ro&immutable=1"))
	if err != nil {
		return bad
	}
	defer db.Close()
	var format int
	if db.QueryRow("PRAGMA user_version").Scan(&format) != nil || format != 3 {
		return fmt.Errorf("%w (state version %d)", bad, format)
	}
	rows, err := db.Query("SELECT sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'")
	if err != nil {
		return bad
	}
	defer rows.Close()
	want := map[string]bool{}
	for _, stmt := range strings.Split(schemaSQL, ";") {
		if stmt = strings.TrimSpace(stmt); stmt != "" {
			want[stmt] = true
		}
	}
	for rows.Next() {
		var stmt string
		if rows.Scan(&stmt) != nil || !want[stmt] {
			return bad
		}
		delete(want, stmt)
	}
	if len(want) > 0 || rows.Err() != nil {
		return bad
	}
	var id, ver, proof string
	if db.QueryRow("SELECT instance,format,evidence FROM installation").Scan(&id, &ver, &proof) != nil || id != instance || ver != Protocol || proof != Protocol {
		return bad
	}
	return nil
}
