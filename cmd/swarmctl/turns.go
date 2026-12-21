package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const turnSchemaSQL = `CREATE TABLE turns(seq INTEGER PRIMARY KEY AUTOINCREMENT,run TEXT NOT NULL,owner TEXT NOT NULL,body BLOB NOT NULL);
 CREATE INDEX turns_run ON turns(run,seq);`

type operationReceipt struct {
	OperationID     string `json:"operation_id"`
	RunID           string `json:"run_id"`
	GoalID          string `json:"goal_id"`
	AppliedRevision int    `json:"applied_revision"`
	Revision        int    `json:"revision"`
	Epoch           int    `json:"epoch"`
	TurnID          string `json:"turn_id,omitempty"`
	Status          string `json:"status"`
}

type goalTurn struct {
	Seq          int64  `json:"seq"`
	ID           string `json:"id"`
	RunID        string `json:"run_id"`
	GoalID       string `json:"goal_id"`
	GoalRevision int    `json:"goal_revision"`
	Revision     int    `json:"revision"`
	Epoch        int    `json:"epoch"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Time         string `json:"time"`
	Source       string `json:"source"`
	DeliveryHash string `json:"delivery_hash,omitempty"`
	OperationID  string `json:"operation_id,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	Task         string `json:"task,omitempty"`
}

type turnPage struct {
	Through   int64      `json:"through"`
	NextAfter int64      `json:"next_after"`
	Items     []goalTurn `json:"items"`
}

func appendTurn(tx *sql.Tx, r *Run, kind, text, operationID, parentID, task string) (string, error) {
	t := goalTurn{ID: uid(), RunID: r.ID, GoalID: r.Goal.ID, GoalRevision: r.Goal.Revision, Revision: r.Revision, Epoch: r.Epoch, Kind: kind, Text: text, Time: now(), Source: r.Request.Source, DeliveryHash: r.Goal.DeliveryHash, OperationID: operationID, ParentID: parentID, Task: task}
	owner := ""
	if one(kind, "question", "answer") {
		if err := tx.QueryRow("SELECT owner FROM questions WHERE run=? AND id=?", r.ID, operationID).Scan(&owner); err != nil {
			return "", err
		}
	}
	_, err := tx.Exec("INSERT INTO turns(run,owner,body) VALUES(?,?,?)", r.ID, owner, jsonBytes(t))
	return t.ID, err
}

// Bind revisions to the snapshot the author saw. The operation result instead
// identifies the committed revision, even after subsequent revisions arrive.
func recordTurns(tx *sql.Tx, r *Run, kind string, data any, c change) error {
	op := c.key
	if strings.HasPrefix(op, "scoped:") {
		_, op, _ = strings.Cut(strings.TrimPrefix(op, "scoped:"), ":")
	}
	if !safeID.MatchString(op) {
		op = ""
	}
	result := operationReceipt{OperationID: op, RunID: r.ID, Revision: r.Revision, Epoch: r.Epoch, Status: "applied"}
	if r.Goal != nil {
		result.GoalID, result.AppliedRevision = r.Goal.ID, r.Goal.Revision
		var prior Run
		if kind == "command.message" || (r.State == "ready" && r.Summary != "" && kind != "created") {
			var b []byte
			if err := tx.QueryRow("SELECT body FROM runs WHERE id=?", r.ID).Scan(&b); err != nil {
				return err
			}
			if err := json.Unmarshal(b, &prior); err != nil {
				return err
			}
		}
		var err error
		// Do not disclose administrator or session correlation keys to project clients.
		turnOp := ""
		if strings.HasPrefix(c.key, "scoped:") {
			turnOp = op
		}
		switch kind {
		case "created":
			result.TurnID, err = appendTurn(tx, r, "created", r.Request.Goal, turnOp, "", "")
		case "command.message", "command.decide":
			cmd, ok := data.(Command)
			if !ok {
				return errors.New("missing command body")
			}
			if kind == "command.message" {
				if prior.Goal == nil || prior.Goal.ID != r.Goal.ID || prior.Goal.Revision+1 != r.Goal.Revision {
					return errors.New("missing original revision")
				}
				result.TurnID, err = appendTurn(tx, &prior, "message", cmd.Value, turnOp, "", cmd.Task)
			} else {
				result.TurnID, err = appendTurn(tx, r, "decision", cmd.Value, turnOp, "", cmd.Task)
			}
		case "command.accept":
			result.TurnID, err = appendTurn(tx, r, "accepted", "已验收交付", turnOp, "", "")
		}
		if err != nil {
			return err
		}
		if r.State == "ready" && r.Summary != "" && (prior.State != "ready" || prior.Revision != r.Revision || prior.Summary != r.Summary) {
			if _, err = appendTurn(tx, r, "summary", trim(r.Summary, 4000), "", "", ""); err != nil {
				return err
			}
		}
	}
	if c.key == "" {
		return nil
	}
	used, err := questionKeyUsed(tx, c.key)
	if err != nil {
		return err
	}
	if used {
		return errors.New("key already used for a question")
	}
	_, err = tx.Exec("INSERT INTO commands(key,fingerprint,run,receipt) VALUES(?,?,?,?)", c.key, c.fingerprint, r.ID, jsonBytes(result))
	return err
}

func (s *Store) receipt(key string) (operationReceipt, error) {
	var b []byte
	var v operationReceipt
	if err := s.db.QueryRow("SELECT receipt FROM commands WHERE key=?", key).Scan(&b); err != nil {
		return v, err
	}
	err := json.Unmarshal(b, &v)
	return v, err
}

// Turns are append-only. Pin the first page's watermark for the entire read;
// neither another run's sequence nor a concurrent insert can skip a turn.
func (s *Store) turns(id string, after, through int64) (turnPage, error) {
	return s.visibleTurns(id, after, through, nil)
}

// Only the original question grant can read its private exchange. Apply the
// same predicate to both cursor checks and page reads, including after restart.
const visibleTurnSQL = ` FROM turns WHERE run=? AND (owner='' OR owner=? OR ?)`

func (s *Store) visibleTurns(id string, after, through int64, g *Grant) (turnPage, error) {
	owner := ""
	if g != nil && g.Control && g.Questions {
		owner = g.Digest
	}
	page := turnPage{Items: []goalTurn{}}
	if through == 0 {
		if err := s.db.QueryRow("SELECT COALESCE(MAX(seq),0)"+visibleTurnSQL, id, owner, g == nil).Scan(&through); err != nil {
			return page, err
		}
	}
	if after > through || after < 0 {
		return page, errors.New("invalid turn range")
	}
	for _, cursor := range []int64{after, through} {
		if cursor != 0 {
			var n int
			if err := s.db.QueryRow("SELECT 1"+visibleTurnSQL+" AND seq=?", id, owner, g == nil, cursor).Scan(&n); err != nil {
				return page, err
			}
		}
	}
	page.Through = through
	rows, err := s.db.Query("SELECT seq,body"+visibleTurnSQL+" AND seq>? AND seq<=? ORDER BY seq LIMIT 100", id, owner, g == nil, after, through)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	size := 0
	for rows.Next() {
		var t goalTurn
		var b []byte
		var seq int64
		if err := rows.Scan(&seq, &b); err != nil {
			return page, err
		}
		if size+len(b) > MaxPayload && len(page.Items) > 0 {
			break
		}
		size += len(b)
		if err := json.Unmarshal(b, &t); err != nil {
			return page, err
		}
		t.Seq = seq
		after = seq
		page.Items = append(page.Items, t)
	}
	if after < through {
		page.NextAfter = after
	}
	return page, rows.Err()
}

func (en *Engine) turnsPage(w http.ResponseWriter, q *http.Request) { en.turnsFor(w, q, nil) }
func (en *Engine) turnsFor(w http.ResponseWriter, q *http.Request, g *Grant) {
	params, err := url.ParseQuery(q.URL.RawQuery)
	var after, through int64
	for k, v := range params {
		if err != nil || !one(k, "after", "through") || len(v) != 1 {
			err = errors.New("invalid parameters")
			break
		}
		var n int64
		n, err = strconv.ParseInt(v[0], 10, 64)
		if err != nil || n < 0 || strconv.FormatInt(n, 10) != v[0] {
			err = errors.New("invalid cursor")
			break
		}
		if k == "after" {
			after = n
		} else {
			through = n
		}
	}
	if err != nil {
		reply(w, 400, object{"error": "invalid turn cursor"})
		return
	}
	id := q.PathValue("id")
	if _, err := en.store.get(id); err != nil {
		reply(w, 404, object{"error": "run unavailable"})
		return
	}
	page, err := en.store.visibleTurns(id, after, through, g)
	if err != nil {
		reply(w, 409, object{"error": "invalid turn range"})
		return
	}
	reply(w, 200, page)
}
