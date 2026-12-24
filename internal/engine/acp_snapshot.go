package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const demoPageSize = 256

type acpSnapshot struct {
	Run
	EventCursor *int64 `json:"event_cursor"`
}

func (s *acpService) trustedSnapshot(ctx context.Context, r *acpRecord) (acpSnapshot, error) {
	var row acpSnapshot
	if !acpID.MatchString(r.RunID) {
		return row, errors.New("no active run")
	}
	b, e := s.call(ctx, "runs/"+r.RunID, nil, "")
	if e != nil {
		return row, e
	}
	if e = json.Unmarshal(b, &row); e != nil {
		return row, e
	}
	if row.Request.Source != "t3" || row.Request.Reference != s.environment+":"+r.ID || row.Request.Project != s.project || row.Path != s.root || row.ID != r.RunID {
		return acpSnapshot{}, errors.New("ACP binding mismatch")
	}
	if row.EventCursor == nil || *row.EventCursor < r.Cursor {
		return acpSnapshot{}, errors.New("missing or regressed runtime event cursor")
	}
	return row, nil
}

func (s *acpService) demoSnapshot(ctx context.Context, r *acpRecord) (acpView, error) {
	// Do not advance the durable cursor until all pages are available.
	probe := *r
	var events []string
	for {
		page, e := s.demoCall(ctx, &probe, "status", "", "")
		if e != nil {
			return acpView{}, e
		}
		if page.ID != r.RunID || page.Cursor < probe.Cursor || (page.Cursor > probe.Cursor) != (len(page.Events) > 0) {
			return acpView{}, errors.New("inconsistent demo event page")
		}
		events = append(events, page.Events...)
		if len(page.Events) < demoPageSize {
			page.Events = events
			return page, nil
		}
		probe.Cursor = page.Cursor
	}
}

func (s *acpService) snapshot(ctx context.Context, r *acpRecord) (acpView, error) {
	if s.demo {
		return s.demoSnapshot(ctx, r)
	}
	row, e := s.trustedSnapshot(ctx, r)
	if e != nil {
		return acpView{}, e
	}
	v := acpView{SessionView: SessionView{ID: row.ID, Cursor: r.Cursor}}
	high := row.EventCursor
	for v.Cursor < *high {
		b, e := s.call(ctx, fmt.Sprintf("runs/%s/events?after=%d", row.ID, v.Cursor), nil, "")
		if e != nil {
			return acpView{}, e
		}
		var events []struct {
			Seq  int64
			Run  string `json:"run_id"`
			Type string
			Data json.RawMessage
		}
		if e = json.Unmarshal(b, &events); e != nil {
			return acpView{}, e
		}
		if len(events) == 0 {
			return acpView{}, errors.New("missing events below the run cursor")
		}
		for _, ev := range events {
			// Sequence numbers are global. Gaps are fine; crossing the exact
			// watermark without ever seeing it means this page is incomplete.
			if v.Cursor == *high {
				break
			}
			if ev.Seq <= v.Cursor || (ev.Seq > *high) || ev.Run != row.ID {
				return acpView{}, errors.New("inconsistent runtime event page")
			}
			v.Cursor = ev.Seq
			label := ev.Type
			if strings.HasPrefix(ev.Type, "attempt.") {
				var a Attempt
				if json.Unmarshal(ev.Data, &a) == nil && a.Task != "" {
					label += " " + a.Task + " @ " + a.Node
					if u := acpAttemptUpdate(a, ev.Type); u != nil {
						v.Updates = append(v.Updates, u)
					}
				}
			}
			v.Events = append(v.Events, fmt.Sprintf("%d:%s", ev.Seq, label))
		}
	}
	v.State, v.Phase, v.Revision = row.State, row.Phase, row.Revision
	v.Summary = trim(row.Summary, 4000)
	if row.State == "ready" && row.Goal != nil && row.Goal.Verified && row.Goal.DeliveryHash != "" && row.Delivery != "" {
		v.Summary += fmt.Sprintf("\ndelivery_hash=%s\nworktree=%s", row.Goal.DeliveryHash, row.Delivery)
	}
	if row.State == "blocked" {
		v.Summary = trim(row.Reason, 500)
		if code := row.blockingAttempt().modelFailure(); code != "" {
			v.Summary = "model_failure=" + code
		}
	}
	if len(row.Tasks) > 0 {
		v.Plan = acpTaskUpdates(row.Run)
	}
	v.Attempts = row.Attempts
	return v, nil
}
