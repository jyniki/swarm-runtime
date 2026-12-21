package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

var ErrNotFound = sql.ErrNoRows

type Tx struct{ tx *sql.Tx }

func (s *Database) BeginWrite() (*Tx, error) { return s.BeginWriteContext(context.Background()) }
func (s *Database) BeginWriteContext(ctx context.Context) (*Tx, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &Tx{tx}, nil
}
func (t *Tx) Commit() error   { return t.tx.Commit() }
func (t *Tx) Rollback() error { return t.tx.Rollback() }

func (t *Tx) SaveRun(id, state, updated string, body []byte, kind string, data []byte) error {
	if _, err := t.tx.Exec("INSERT OR REPLACE INTO runs VALUES(?,?,?,?)", id, state, updated, body); err != nil {
		return err
	}
	return t.event(id, updated, kind, data)
}
func (t *Tx) event(id, updated, kind string, data []byte) error {
	_, err := t.tx.Exec("INSERT INTO events(run,time,type,data) VALUES(?,?,?,?)", id, updated, kind, data)
	return err
}
func (s *Database) RunBody(id string, body *[]byte) error {
	return s.conn.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(body)
}
func (t *Tx) RunBody(id string, body *[]byte) error {
	return t.tx.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(body)
}
func (s *Database) Snapshot(id string, body *[]byte, cursor *int64) error {
	return s.conn.QueryRow(`SELECT body, COALESCE((SELECT MAX(seq) FROM events WHERE run=runs.id),0) FROM runs WHERE id=?`, id).Scan(body, cursor)
}
func (s *Database) Command(key string) (fp, id string, err error) {
	err = s.conn.QueryRow("SELECT fingerprint,run FROM commands WHERE key=?", key).Scan(&fp, &id)
	return
}
func (t *Tx) GoalRun(goal string) (string, error) {
	return optionalID(t.tx.QueryRow("SELECT run FROM goals WHERE id=?", goal))
}
func (t *Tx) ClaimGoal(goal, run, prior string) error {
	if prior == "" {
		_, err := t.tx.Exec("INSERT INTO goals(id,run) VALUES(?,?)", goal, run)
		return err
	}
	res, err := t.tx.Exec("UPDATE goals SET run=? WHERE id=? AND run=?", run, goal, prior)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("superseded goal run")
	}
	return nil
}

func (s *Database) IDs(active bool) ([]string, error) {
	q := "SELECT id FROM runs"
	if active {
		q += " WHERE state IN ('queued','running','cancelling','pausing','switching','revising','waiting')"
	}
	q += " ORDER BY updated"
	rows, e := s.conn.Query(q)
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

// Sequence numbers are global. A different run's cursor can silently hide
// events, even if it is below this run's current high-water mark.
func (s *Database) CheckCursor(id string, seq int64) error {
	if seq == 0 {
		return nil
	}
	var ok bool
	if err := s.conn.QueryRow("SELECT EXISTS(SELECT 1 FROM events WHERE run=? AND seq=?)", id, seq).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("cursor does not belong to this run; refresh from 0")
	}
	return nil
}

func (s *Database) Events(id string, after int64) ([]protocol.Event, error) {
	rows, e := s.conn.Query("SELECT seq,run,time,type,data FROM events WHERE run=? AND seq>? ORDER BY seq LIMIT 256", id, after)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []protocol.Event{}
	for rows.Next() {
		var v protocol.Event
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

func (s *Database) ListRuns(source, ref string) ([]map[string]string, error) {
	rows, e := s.conn.Query(`SELECT id,state,updated,json_extract(CAST(body AS TEXT),'$.request.project'),json_extract(CAST(body AS TEXT),'$.request.goal') FROM runs WHERE ( ?='' OR id IN (SELECT run FROM links WHERE source=? AND ref=?)) ORDER BY updated DESC LIMIT 500`, source, source, ref)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []map[string]string{}
	for rows.Next() {
		var id, state, ts, project, goal string
		if err := rows.Scan(&id, &state, &ts, &project, &goal); err != nil {
			return nil, err
		}
		list = append(list, map[string]string{"id": id, "state": state, "updated": ts, "project": project, "goal": goal})
	}
	return list, rows.Err()
}
