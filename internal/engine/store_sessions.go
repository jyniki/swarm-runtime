package engine

import (
	"database/sql"
	"errors"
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
func (s *Store) sessionRun(ref string) (string, error) {
	return optionalID(s.db.QueryRow("SELECT run FROM sessions WHERE ref=?", ref))
}
func (s *Store) commandRun(key string) (string, error) {
	return optionalID(s.db.QueryRow("SELECT run FROM commands WHERE key=?", key))
}
func (s *Store) sessionAction(ref, event string) (string, string, error) {
	var op, id string
	err := s.db.QueryRow("SELECT op,run FROM session_actions WHERE ref=? AND event=?", ref, event).Scan(&op, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return op, id, err
}
func (s *Store) sessionHistory(ref string) ([]string, error) {
	rows, err := s.db.Query("SELECT run FROM session_history WHERE ref=? ORDER BY seq DESC", ref)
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
func (s *Store) bindSession(ref, source, id, op, event string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = bindTx(tx, ref, source, id, op, event); e != nil {
		return e
	}
	return tx.Commit()
}
func bindTx(tx *sql.Tx, ref, source, id, op, event string) error {
	if op == "use" {
		var owned string
		if err := tx.QueryRow("SELECT run FROM session_history WHERE ref=? AND run=?", ref, id).Scan(&owned); err != nil {
			return errors.New("run not associated with this session")
		}
	}
	query := "INSERT INTO sessions(ref,run) VALUES(?,?)"
	if one(op, "new", "use") {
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
	if _, e := tx.Exec("INSERT OR IGNORE INTO links VALUES(?,?,?)", source, ref, id); e != nil {
		return e
	}
	_, e := tx.Exec("INSERT INTO events(run,time,type,data) VALUES(?,?,?,?)", id, now(), "session.bound", jsonBytes(object{"source": source, "op": op}))
	return e
}
