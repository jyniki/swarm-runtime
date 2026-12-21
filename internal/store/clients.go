package store

import (
	"context"
	"encoding/json"
)

func (s *Database) ReceiptID(key string) (string, error) {
	var id string
	e := s.conn.QueryRow("SELECT run FROM commands WHERE key=?", key).Scan(&id)
	return id, e
}

// A matching title or project ID alone is never enough to disclose a run.
const authorizedRecords = ` FROM records
 JOIN json_each(?) g ON json_extract(data,'$.request.project')=json_extract(g.value,'$.project')
 AND json_extract(data,'$.request.source')=json_extract(g.value,'$.client')
 AND json_extract(data,'$.request.base')=json_extract(g.value,'$.base')
 AND json_extract(data,'$.path')=json_extract(g.value,'$.root') AND json_extract(data,'$.origin')=json_extract(g.value,'$.origin') `

func (s *Database) VisibleRuns(grants json.RawMessage) ([]map[string]string, error) {
	rows, err := s.conn.Query(`WITH records AS (SELECT id,state,updated,CAST(body AS TEXT) AS data FROM runs)
 SELECT records.id,state,updated,json_extract(data,'$.request.goal'),json_extract(data,'$.request.project')`+authorizedRecords+`ORDER BY updated DESC,records.id LIMIT 500`, string(grants))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var id, state, updated, goal, project string
		if err = rows.Scan(&id, &state, &updated, &goal, &project); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"id": id, "project": project, "goal": goal, "state": state, "updated": updated})
	}
	return out, rows.Err()
}

// A later status update of an earlier Run must not switch a chat's current goal.
func (s *Database) LatestOrca(ref string) (string, error) {
	return optionalID(s.conn.QueryRow(`SELECT run FROM links WHERE source='orca' AND ref=? ORDER BY rowid DESC LIMIT 1`, ref))
}

func (s *Database) Inbox(ctx context.Context, grants json.RawMessage, visit func(int, []byte) error) error {
	rows, err := s.conn.QueryContext(ctx, `WITH records AS (
 SELECT id,updated,CAST(body AS TEXT) AS data FROM runs
 WHERE state IN ('running','queued','revising','pausing','waiting','ready','blocked','paused'))
 SELECT g.key,records.data`+authorizedRecords+`
 JOIN goals ON goals.run=records.id AND goals.id=json_extract(data,'$.goal.id')
 ORDER BY records.updated DESC,records.id`, string(grants))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var body []byte
		if err := rows.Scan(&i, &body); err != nil {
			return err
		}
		if err := visit(i, body); err != nil {
			return err
		}
	}
	return rows.Err()
}
