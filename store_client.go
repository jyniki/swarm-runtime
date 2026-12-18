package main

func (s *Store) receiptID(key string) (string, error) {
	var id string
	e := s.db.QueryRow("SELECT run FROM commands WHERE key=?", key).Scan(&id)
	return id, e
}
func (s *Store) visibleRuns(g *Grant) ([]map[string]string, error) {
	rows, err := s.db.Query(`WITH records AS (SELECT id,state,updated,CAST(body AS TEXT) AS data FROM runs)
 SELECT id,state,updated,json_extract(data,'$.request.goal') FROM records WHERE json_extract(data,'$.request.project')=? AND json_extract(data,'$.request.base')=? AND json_extract(data,'$.path')=? AND json_extract(data,'$.origin')=? ORDER BY updated DESC LIMIT 500`, g.Project, g.Base, g.Root, g.Origin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var id, state, updated, goal string
		if err = rows.Scan(&id, &state, &updated, &goal); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"id": id, "project": g.Project, "goal": goal, "state": state, "updated": updated})
	}
	return out, rows.Err()
}

// A later status update of an earlier Run must not switch a chat's current goal.
func (s *Store) latestOrca(ref string) (string, error) {
	return optionalID(s.db.QueryRow(`SELECT run FROM links WHERE source='orca' AND ref=? ORDER BY rowid DESC LIMIT 1`, ref))
}
