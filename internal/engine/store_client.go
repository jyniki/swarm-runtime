package engine

func (s *Store) receiptID(key string) (string, error) {
	var id string
	e := s.db.QueryRow("SELECT run FROM commands WHERE key=?", key).Scan(&id)
	return id, e
}

// A matching title or project ID alone is never enough to disclose a run.
const authorizedRecords = ` FROM records
 JOIN json_each(?) g ON json_extract(data,'$.request.project')=json_extract(g.value,'$.project')
 AND json_extract(data,'$.request.source')=json_extract(g.value,'$.client')
 AND json_extract(data,'$.request.base')=json_extract(g.value,'$.base')
 AND json_extract(data,'$.path')=json_extract(g.value,'$.root') AND json_extract(data,'$.origin')=json_extract(g.value,'$.origin') `

func (s *Store) visibleRuns(grants []Grant) ([]map[string]string, error) {
	rows, err := s.db.Query(`WITH records AS (SELECT id,state,updated,CAST(body AS TEXT) AS data FROM runs)
 SELECT records.id,state,updated,json_extract(data,'$.request.goal'),json_extract(data,'$.request.project')`+authorizedRecords+`ORDER BY updated DESC,records.id LIMIT 500`, string(jsonBytes(grants)))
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
func (s *Store) latestOrca(ref string) (string, error) {
	return optionalID(s.db.QueryRow(`SELECT run FROM links WHERE source='orca' AND ref=? ORDER BY rowid DESC LIMIT 1`, ref))
}
