package store

import (
	"encoding/json"
	"errors"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func (t *Tx) AppendTurn(turn protocol.Turn) error {
	owner := ""
	if turn.Kind == "question" || turn.Kind == "answer" {
		if err := t.tx.QueryRow("SELECT owner FROM questions WHERE run=? AND id=?", turn.RunID, turn.OperationID).Scan(&owner); err != nil {
			return err
		}
	}
	data, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec("INSERT INTO turns(run,owner,body) VALUES(?,?,?)", turn.RunID, owner, data)
	return err
}
func (t *Tx) RecordCommand(key, fp string, receipt protocol.Receipt) error {
	var used bool
	if err := t.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM question_keys WHERE key=?)`, key).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("key already used for a question")
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec("INSERT INTO commands(key,fingerprint,run,receipt) VALUES(?,?,?,?)", key, fp, receipt.RunID, data)
	return err
}
func (s *Database) Receipt(key string) (protocol.Receipt, error) {
	var b []byte
	var v protocol.Receipt
	if err := s.conn.QueryRow("SELECT receipt FROM commands WHERE key=?", key).Scan(&b); err != nil {
		return v, err
	}
	err := json.Unmarshal(b, &v)
	return v, err
}

// Only the original question grant can read its private exchange. Apply the
// same predicate to both cursor checks and page reads, including after restart.
const visibleTurnSQL = ` FROM turns WHERE run=? AND (owner='' OR owner=? OR ?)`

func (s *Database) VisibleTurns(id string, after, through int64, owner string, admin bool) (protocol.TurnPage, error) {
	page := protocol.TurnPage{Items: []protocol.Turn{}}
	if through == 0 {
		if err := s.conn.QueryRow("SELECT COALESCE(MAX(seq),0)"+visibleTurnSQL, id, owner, admin).Scan(&through); err != nil {
			return page, err
		}
	}
	if after > through || after < 0 {
		return page, errors.New("invalid turn range")
	}
	for _, cursor := range []int64{after, through} {
		if cursor != 0 {
			var n int
			if err := s.conn.QueryRow("SELECT 1"+visibleTurnSQL+" AND seq=?", id, owner, admin, cursor).Scan(&n); err != nil {
				return page, err
			}
		}
	}
	page.Through = through
	rows, err := s.conn.Query("SELECT seq,body"+visibleTurnSQL+" AND seq>? AND seq<=? ORDER BY seq LIMIT 100", id, owner, admin, after, through)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	size := 0
	for rows.Next() {
		var t protocol.Turn
		var b []byte
		var seq int64
		if err := rows.Scan(&seq, &b); err != nil {
			return page, err
		}
		if size+len(b) > protocol.MaxPayload && len(page.Items) > 0 {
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
