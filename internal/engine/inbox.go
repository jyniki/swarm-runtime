package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Each actionable run appears once, even when several milestones are open.
// Reopening the run fetches the complete set of decisions and current actions.
type inboxItem struct {
	ID           string `json:"id"`
	Project      string `json:"project"`
	Goal         string `json:"goal"`
	State        string `json:"state"`
	Updated      string `json:"updated"`
	Category     string `json:"category"`
	Revision     int    `json:"revision"`
	Epoch        int    `json:"epoch"`
	GoalID       string `json:"goal_id"`
	GoalRevision int    `json:"goal_revision"`
	Expires      string `json:"expires,omitempty"`
	Task         string `json:"task,omitempty"`
	deadline     time.Time
}

type inboxPage struct {
	Blocked    int         `json:"blocked"`
	Snapshot   string      `json:"snapshot"`
	Decisions  int         `json:"decisions"`
	Reviews    int         `json:"reviews"`
	Active     int         `json:"active"`
	NextOffset int         `json:"next_offset"`
	Items      []inboxItem `json:"items"`
}

func inboxCursor(q *http.Request) (int, string, bool) {
	values, err := url.ParseQuery(q.URL.RawQuery)
	if err != nil || len(values["offset"]) > 1 || len(values["snapshot"]) > 1 {
		return 0, "", false
	}
	offset := 0
	if values.Has("offset") {
		offset, err = strconv.Atoi(values.Get("offset"))
		if err != nil || offset < 0 || strconv.Itoa(offset) != values.Get("offset") {
			return 0, "", false
		}
	}
	snapshot := values.Get("snapshot")
	if (offset > 0 || values.Has("snapshot")) && (len(snapshot) != 64 || !hashRE.MatchString(snapshot)) {
		return 0, "", false
	}
	return offset, snapshot, true
}

// Read the entire authorized projection in one SQLite snapshot. The goals join
// excludes superseded runs; the recent-history limit does not apply here.
func (en *Engine) inbox(ctx context.Context, grants []Grant, offset int, snapshot string) (inboxPage, error) {
	var page inboxPage
	rows, err := en.store.db.QueryContext(ctx, `WITH records AS (
 SELECT id,updated,CAST(body AS TEXT) AS data FROM runs
 WHERE state IN ('running','queued','revising','pausing','waiting','ready','blocked','paused'))
 SELECT g.key,records.data`+authorizedRecords+`
 JOIN goals ON goals.run=records.id AND goals.id=json_extract(data,'$.goal.id')
 ORDER BY records.updated DESC,records.id`, string(jsonBytes(grants)))
	if err != nil {
		return page, err
	}
	defer rows.Close()
	at := time.Now()
	var decisions, blocked, reviews, active []inboxItem
	for rows.Next() {
		var index int
		var body []byte
		if err := rows.Scan(&index, &body); err != nil {
			return page, err
		}
		var r Run
		if err := json.Unmarshal(body, &r); err != nil {
			return page, err
		}
		if r.Goal == nil || r.Goal.Accepted || r.CancelRequested {
			continue
		}
		item := inboxItem{ID: r.ID, Project: r.Request.Project, Goal: r.Request.Goal, State: r.State, Updated: r.Updated,
			Revision: r.Revision, Epoch: r.Epoch, GoalID: r.Goal.ID, GoalRevision: r.Goal.Revision}
		actions, decision := grants[index].actionsAt(&r, at)
		switch {
		case decision != nil && r.checksMatch(en.c):
			item.Category, item.Task, item.Expires = "decision", decision.Task, decision.Expires
			item.deadline, _ = time.Parse(time.RFC3339Nano, decision.Expires)
			decisions = append(decisions, item)
		case one(r.State, "blocked", "paused"):
			item.Category = "blocked"
			blocked = append(blocked, item)
		case one("accept", actions...) && r.Request.Policy != nil && r.checksMatch(en.c) && r.validateAcceptance() == nil:
			// Only the bound evidence is inspected here. The delivery read and
			// acceptance command independently recheck the live worktree.
			item.Category = "review"
			reviews = append(reviews, item)
		case one(r.State, "running", "queued", "revising", "pausing"):
			item.Category = "active"
			active = append(active, item)
		}
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	slices.SortStableFunc(decisions, func(a, b inboxItem) int { return a.deadline.Compare(b.deadline) })
	page.Decisions, page.Reviews, page.Active = len(decisions), len(reviews), len(active)
	page.Blocked = len(blocked)
	items := slices.Concat(decisions, blocked, reviews, active)
	// Include scope as well as the complete ordered list, so expiry, changed
	// authorization or updates outside this page invalidate continuation.
	page.Snapshot = digest(jsonBytes([]any{en.c.Instance, grants, items}))
	if snapshot != "" && page.Snapshot != snapshot || offset > 0 && offset >= len(items) {
		return inboxPage{}, errors.New("inbox changed; refresh from the first page")
	}
	page.Items = []inboxItem{}
	bytes := 0
	for _, item := range items[offset:] {
		bytes += len(jsonBytes(item))
		if len(page.Items) >= 100 || bytes > MaxPayload {
			page.NextOffset = offset + len(page.Items)
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}
