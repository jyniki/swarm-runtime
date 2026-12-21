package engine

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func appendTurn(tx *store.Tx, r *Run, kind, text, operationID, parentID, task string) (string, error) {
	t := protocol.Turn{ID: uid(), RunID: r.ID, GoalID: r.Goal.ID, GoalRevision: r.Goal.Revision, Revision: r.Revision, Epoch: r.Epoch, Kind: kind, Text: text, Time: now(), Source: r.Request.Source, DeliveryHash: r.Goal.DeliveryHash, OperationID: operationID, ParentID: parentID, Task: task}
	return t.ID, tx.AppendTurn(t)
}

// Bind revisions to the snapshot the author saw. The operation result instead
// identifies the committed revision, even after subsequent revisions arrive.
func recordTurns(tx *store.Tx, r *Run, kind string, data any, c change) error {
	op := c.key
	if strings.HasPrefix(op, "scoped:") {
		_, op, _ = strings.Cut(strings.TrimPrefix(op, "scoped:"), ":")
	}
	if !safeID.MatchString(op) {
		op = ""
	}
	result := protocol.Receipt{OperationID: op, RunID: r.ID, Revision: r.Revision, Epoch: r.Epoch, Status: "applied"}
	if r.Goal != nil {
		result.GoalID, result.AppliedRevision = r.Goal.ID, r.Goal.Revision
		var prior Run
		if kind == "command.message" || (r.State == "ready" && r.Summary != "" && kind != "created") {
			var b []byte
			if err := tx.RunBody(r.ID, &b); err != nil {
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
	return tx.RecordCommand(c.key, c.fingerprint, result)
}

// Turns are append-only. Pin the first page's watermark for the entire read;
// neither another run's sequence nor a concurrent insert can skip a turn.
func (s *Store) turns(id string, after, through int64) (protocol.TurnPage, error) {
	return s.visibleTurns(id, after, through, nil)
}

func (s *Store) visibleTurns(id string, after, through int64, g *Grant) (protocol.TurnPage, error) {
	owner := ""
	if g != nil && g.Control && g.Questions {
		owner = g.Digest
	}
	return s.db.VisibleTurns(id, after, through, owner, g == nil)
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
