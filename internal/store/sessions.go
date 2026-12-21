package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Empty IDs denote a missing binding. Other database errors are never
// interpreted as a request to create a new run.
func optionalID(row *sql.Row) (string, error) {
	var id string
	err := row.Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (s *Database) SessionRun(ref string) (string, error) {
	return optionalID(s.conn.QueryRow("SELECT run FROM sessions WHERE ref=?", ref))
}
func (s *Database) CommandRun(key string) (string, error) {
	return optionalID(s.conn.QueryRow("SELECT run FROM commands WHERE key=?", key))
}
func (s *Database) SessionAction(ref, event string) (string, string, error) {
	var op, id string
	err := s.conn.QueryRow("SELECT op,run FROM session_actions WHERE ref=? AND event=?", ref, event).Scan(&op, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return op, id, err
}
func (s *Database) SessionHistory(ref string) ([]string, error) {
	rows, err := s.conn.Query("SELECT run FROM session_history WHERE ref=? ORDER BY seq DESC", ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
func (s *Database) BindSession(ref, source, id, op, event string) error {
	tx, e := s.BeginWrite()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = tx.Bind(ref, source, id, op, event); e != nil {
		return e
	}
	return tx.Commit()
}
func (t *Tx) Bind(ref, source, id, op, event string) error {
	tx := t.tx
	if op == "use" {
		var owned string
		if err := tx.QueryRow("SELECT run FROM session_history WHERE ref=? AND run=?", ref, id).Scan(&owned); err != nil {
			return errors.New("run not associated with this session")
		}
	}
	query := "INSERT INTO sessions(ref,run) VALUES(?,?)"
	if op == "new" || op == "use" {
		query += " ON CONFLICT(ref) DO UPDATE SET run=excluded.run"
	}
	if _, e := tx.Exec(query, ref, id); e != nil {
		return e
	}
	if _, e := tx.Exec("INSERT OR IGNORE INTO session_history(ref,run) VALUES(?,?)", ref, id); e != nil {
		return e
	}
	if event != "" {
		if _, e := tx.Exec("INSERT INTO session_actions VALUES(?,?,?,?)", ref, event, op, id); e != nil {
			return e
		}
	}
	if err := t.Link(source, ref, id); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]string{"source": source, "op": op})
	if err != nil {
		return err
	}
	return t.event(id, time.Now().UTC().Format(time.RFC3339Nano), "session.bound", data)
}
func (t *Tx) Link(source, ref, id string) error {
	_, err := t.tx.Exec("INSERT OR IGNORE INTO links VALUES(?,?,?)", source, ref, id)
	return err
}
