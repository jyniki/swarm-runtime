package engine

import (
	"encoding/json"
	"errors"

	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

type Store struct{ db *store.Database }
type Event = protocol.Event

func openStore() (*Store, error) {
	db, err := store.Open(home())
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}
func (s *Store) close() { s.db.Close() }
func (s *Store) get(id string) (*Run, error) {
	var b []byte
	if e := s.db.RunBody(id, &b); e != nil {
		return nil, e
	}
	var r Run
	return &r, json.Unmarshal(b, &r)
}
func (s *Store) replay(key, hash string) (*Run, error) {
	if key == "" {
		return nil, errors.New("idempotency key required")
	}
	h, id, e := s.db.Command(key)
	if errors.Is(e, store.ErrNotFound) {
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

type sessionBinding struct{ op, event string }

type change struct {
	key, fingerprint string
	source, ref      string
	binding          *sessionBinding
}

func (s *Store) save(r *Run, kind string, data any, c change) error {
	tx, e := s.db.BeginWrite()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if r.Goal != nil {
		if e = reserveGoal(tx, r, kind == "created"); e != nil {
			return e
		}
	}
	r.Updated = now()
	if e = recordTurns(tx, r, kind, data, c); e != nil {
		return e
	}
	source, ref := c.source, c.ref
	if binding := c.binding; binding != nil {
		if !one(binding.op, "start", "new") || source == "" || ref == "" || (binding.op == "new") != (binding.event != "") {
			return errors.New("invalid creation binding")
		}
		if e = tx.Bind(ref, source, r.ID, binding.op, binding.event); e != nil {
			return e
		}
	} else if source != "" && ref != "" {
		if e = tx.Link(source, ref, r.ID); e != nil {
			return e
		}
	}
	if e = tx.SaveRun(r.ID, r.State, r.Updated, jsonBytes(r), kind, jsonBytes(data)); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) record(r *Run, k string, d any) error { return s.save(r, k, d, change{}) }

// Read both values in one SQLite snapshot so a client can drain a finite
// event range without advancing its cursor past the state it rendered.
type runSnapshot struct {
	*Run
	EventCursor int64 `json:"event_cursor"`
}

func (s *Store) snapshot(id string) (runSnapshot, error) {
	var b []byte
	var row runSnapshot
	err := s.db.Snapshot(id, &b, &row.EventCursor)
	if err != nil {
		return row, err
	}
	err = json.Unmarshal(b, &row.Run)
	return row, err
}
