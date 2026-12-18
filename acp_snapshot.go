package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Older runtimes return only a Run, with no high-water mark. Those and the
// fixed Demo endpoint use 256-entry pages with no explicit continuation bit.
const acpLegacyPageSize = 256

type acpSnapshot struct {
	Run
	EventCursor *int64 `json:"event_cursor"`
}

func (s *acpService) trustedSnapshot(ctx context.Context, r *acpRecord) (acpSnapshot, error) {
	var row acpSnapshot
	if !acpID.MatchString(r.RunID) {
		return row, errors.New("no active run")
	}
	b, e := call(ctx, "runs/"+r.RunID, nil, "")
	if e != nil {
		return row, e
	}
	if e = json.Unmarshal(b, &row); e != nil {
		return row, e
	}
	if row.Request.Source != "t3" || row.Request.Reference != s.environment+":"+r.ID || row.Request.Project != s.project || row.Path != s.root || row.ID != r.RunID {
		return acpSnapshot{}, errors.New("ACP binding mismatch")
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
		if len(page.Events) < acpLegacyPageSize {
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
	if high != nil && *high < r.Cursor {
		return acpView{}, errors.New("runtime event cursor moved backwards")
	}
	for high == nil || v.Cursor < *high {
		b, e := call(ctx, fmt.Sprintf("runs/%s/events?after=%d", row.ID, v.Cursor), nil, "")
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
		if high != nil && len(events) == 0 {
			return acpView{}, errors.New("missing events below the run cursor")
		}
		for _, ev := range events {
			// Sequence numbers are global. Gaps are fine; crossing the exact
			// watermark without ever seeing it means this page is incomplete.
			if high != nil && v.Cursor == *high {
				break
			}
			if ev.Seq <= v.Cursor || (high != nil && ev.Seq > *high) || (ev.Run != "" && ev.Run != row.ID) {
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
		if high == nil && len(events) < acpLegacyPageSize {
			break
		}
	}
	if high == nil && len(v.Events) > 0 {
		// Legacy servers cannot pin a snapshot. At least render a plan no
		// older than the events just read; never infer a cursor from this GET.
		row, e = s.trustedSnapshot(ctx, r)
		if e != nil {
			return acpView{}, e
		}
	}
	v.State, v.Phase, v.Revision = row.State, row.Phase, row.Revision
	v.Summary = trim(row.Summary, 4000)
	if row.State == "blocked" {
		v.Summary = trim(row.Reason, 500)
	}
	if len(row.Tasks) > 0 {
		v.Plan = acpTaskUpdates(row.Run)
	}
	v.Attempts = row.Attempts
	return v, nil
}
