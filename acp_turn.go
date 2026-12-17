package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *acpService) say(r *acpRecord, text string) error {
	update := acpText("agent", text+"\n")
	r.History = append(r.History, update)
	if e := s.save(r); e != nil {
		return e
	}
	s.notify(r.ID, update)
	return nil
}

// This struct also accepts incremental gateway upgrades; unknown data never
// propagates to the ACP client (in particular, source paths and raw traces).
type acpView struct {
	SessionView

	Summary string   `json:"summary,omitempty"`
	Updates []object `json:"-"`
}

func (s *acpService) demoCall(ctx context.Context, r *acpRecord, op, key, value string) (acpView, error) {
	payload := object{"source": "t3", "environment": s.environment, "conversation": r.ID, "op": op}
	if one(op, "status", "cancel") && r.RunID != "" {
		payload["run_id"] = r.RunID
	}
	if op == "status" {
		payload["after"] = r.Cursor
	}
	if op == "new" || op == "use" {
		payload["event_id"] = key
	}
	if one(op, "use", "attach") {
		payload["run_id"] = value
	}
	b, e := call(ctx, "demo/session", payload, "")
	var v acpView
	if e == nil {
		e = json.Unmarshal(b, &v)
	}
	return v, e
}
func (s *acpService) trustedSnapshot(ctx context.Context, r *acpRecord) (Run, error) {
	old, e := current(ctx, r.RunID)
	if e != nil {
		return Run{}, e
	}
	if old.Request.Source != "t3" || old.Request.Reference != s.environment+":"+r.ID || old.Request.Project != s.project || old.Path != s.root || old.ID != r.RunID {
		return Run{}, errors.New("ACP binding mismatch")
	}
	return old, nil
}
func (s *acpService) snapshot(ctx context.Context, r *acpRecord) (acpView, error) {
	if s.demo {
		return s.demoCall(ctx, r, "status", "", "")
	}
	if r.RunID == "" {
		return acpView{}, errors.New("no active run")
	}
	row, e := s.trustedSnapshot(ctx, r)
	if e != nil {
		return acpView{}, e
	}
	v := acpView{SessionView: SessionView{ID: row.ID, State: row.State, Phase: row.Phase, Revision: row.Revision, Cursor: r.Cursor}, Summary: trim(row.Summary, 4000)}
	if row.State == "blocked" {
		v.Summary = trim(row.Reason, 500)
	}
	b, e := call(ctx, fmt.Sprintf("runs/%s/events?after=%d", row.ID, r.Cursor), nil, "")
	if e != nil {
		return v, e
	}
	var events []struct {
		Seq  int64
		Type string
		Data json.RawMessage
	}
	if e = json.Unmarshal(b, &events); e != nil {
		return v, e
	}
	for _, ev := range events {
		if ev.Seq <= v.Cursor {
			continue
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
	if len(row.Tasks) > 0 && len(v.Events) > 0 {
		v.Updates = append(v.Updates, acpTaskUpdates(row))
	}
	return v, nil
}
func (s *acpService) submit(ctx context.Context, r *acpRecord) (acpView, error) {
	p := r.Pending
	var v acpView
	if s.demo {
		out, e := s.demoCall(ctx, r, p.Op, p.Key, p.Text)
		if e != nil {
			return v, e
		}
		v = out
	} else {
		var b []byte
		var e error
		if p.Op == "new" {
			q := Request{Project: s.project, Goal: p.Text, Mode: "local", Source: "t3", Reference: s.environment + ":" + r.ID}
			b, e = call(ctx, "runs", q, p.Key)
		} else {
			if _, e = s.trustedSnapshot(ctx, r); e != nil {
				return v, e
			}
			b, e = call(ctx, "runs/"+r.RunID+"/commands", Command{Op: p.Op, Value: p.Text, Epoch: p.Epoch, Revision: p.Revision}, p.Key)
		}
		if e != nil {
			return v, e
		}
		var row Run
		if e = json.Unmarshal(b, &row); e != nil {
			return v, e
		}
		if row.Request.Project != s.project || row.Path != s.root || row.Request.Source != "t3" || row.Request.Reference != s.environment+":"+r.ID {
			return v, errors.New("runtime response does not match ACP origin")
		}
		v.ID = row.ID
	}
	if !acpID.MatchString(v.ID) {
		return v, errors.New("malformed run receipt")
	}
	if r.RunID != v.ID {
		r.Cursor = 0
	}
	r.RunID = v.ID
	r.Pending = nil
	if e := s.save(r); e != nil {
		return v, e
	}
	if !s.demo {
		return s.snapshot(ctx, r)
	}
	return v, nil
}

func (s *acpService) operation(ctx context.Context, r *acpRecord, msg string) (*acpPending, error) {
	p := &acpPending{Key: "acp:" + r.ID + ":" + uid()}
	if r.Pending != nil {
		if msg != "/recover" {
			return nil, errors.New("operation pending; use /recover before sending new commands")
		}
		return r.Pending, nil
	}
	if msg == "/recover" {
		return nil, errors.New("nothing to recover")
	}
	if s.demo {
		switch {
		case msg == "SWARM_DEMO_STATUS" || msg == "/status":
			p.Op = "status"
		case msg == "SWARM_DEMO_CHECK" || msg == "/check":
			p.Op = "start"
		case msg == "/new":
			p.Op = "new"
		case msg == "/history":
			p.Op = "history"
		case strings.HasPrefix(msg, "/attach ") && acpID.MatchString(strings.TrimSpace(msg[8:])):
			if r.RunID != "" && r.RunID != strings.TrimSpace(msg[8:]) {
				return nil, errors.New("already bound; attach only in an empty thread")
			}
			p.Op = "attach"
			p.Text = strings.TrimSpace(msg[8:])
		case strings.HasPrefix(msg, "/use ") && acpID.MatchString(strings.TrimSpace(msg[5:])):
			p.Op = "use"
			p.Text = strings.TrimSpace(msg[5:])
		case msg == "/cancel":
			p.Op = "cancel"
		default:
			return nil, errors.New("Demo accepts only /check, /new, /status, /history, /attach RUN_ID, /use RUN_ID and /cancel")
		}
	} else {
		switch {
		case one(msg, "/status", "/pause", "/resume", "/cancel"):
			p.Op = msg[1:]
		case strings.HasPrefix(msg, "/new "):
			p.Op = "new"
			p.Text = strings.TrimSpace(msg[5:])
			if p.Text == "" {
				return nil, errors.New("missing goal")
			}
		case strings.HasPrefix(msg, "/"):
			return nil, errors.New("available commands: /new GOAL /status /pause /resume /cancel /recover")
		case r.RunID == "":
			p.Op = "new"
			p.Text = msg
		default:
			p.Op = "message"
			p.Text = msg
		}
		if p.Op != "new" && p.Op != "status" {
			row, e := s.trustedSnapshot(ctx, r)
			if e != nil {
				return nil, e
			}
			p.Epoch = row.Epoch
			p.Revision = row.Revision
		}
	}
	return p, nil
}
func (s *acpService) turn(parent, ctx context.Context, r *acpRecord, text string) (string, error) {
	p, e := s.operation(parent, r, text)
	if e != nil {
		return "", e
	}
	if ctx.Err() != nil {
		return "cancelled", nil
	}
	if !s.demo && one(p.Op, "new", "resume", "message") && !s.authorize(ctx, r, p) {
		return "cancelled", nil
	}
	r.History = append(r.History, acpText("user", text))
	if p.Op == "history" {
		v, e := s.demoCall(parent, r, "history", "", "")
		if e != nil {
			return "", e
		}
		return "end_turn", s.say(r, string(jsonBytes(v.History)))
	}
	var v acpView
	if p.Op == "status" {
		v, e = s.snapshot(parent, r)
	} else {
		// Journal before crossing the process boundary. A lost response is
		// recoverable by replaying the *same* request, never by resubmission.
		r.Pending = p
		if e = s.save(r); e != nil {
			return "", e
		}
		v, e = s.submit(parent, r)
		if e != nil && strings.HasPrefix(e.Error(), "HTTP 409:") {
			r.Pending = nil
			if err := s.save(r); err != nil {
				return "", err
			}
		}
	}
	if e != nil {
		return "", e
	}
	if e = s.say(r, fmt.Sprintf("Swarm run=%s", v.ID)); e != nil {
		return "", e
	}
	deadline := time.NewTimer(s.wait)
	defer deadline.Stop()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		if v.ID != r.RunID {
			return "", errors.New("session run changed externally; use /status to refresh")
		}
		if e = s.progress(r, v); e != nil {
			return "", e
		}
		passive := one(p.Op, "status", "pause", "use", "attach")
		complete := one(v.State, "ready", "blocked", "cancelled", "paused", "awaiting_review", "choosing")
		if ctx.Err() != nil {
			if parent.Err() != nil {
				return "cancelled", nil
			}
			if !passive && !complete && p.Op != "cancel" {
				stop, e := s.operation(parent, r, "/cancel")
				if e != nil {
					return "", e
				}
				r.Pending = stop
				if e = s.save(r); e != nil {
					return "", e
				}
				out, e := s.submit(parent, r)
				if e != nil {
					return "", e
				}
				v = out
			}
			return "cancelled", s.say(r, fmt.Sprintf("run=%s state=%s; /status to check", v.ID, v.State))
		}
		if complete || passive {
			line := fmt.Sprintf("run=%s state=%s phase=%s revision=%d", v.ID, v.State, v.Phase, v.Revision)
			if s.demo && v.Verified {
				line = "SWARM_OK 100 cases passed; integration verified; " + line
			}
			if v.Summary != "" {
				line += "\n" + v.Summary
			}
			return "end_turn", s.say(r, line)
		}
		select {
		case <-ctx.Done():
			continue
		case <-deadline.C:
			return "end_turn", s.say(r, "Stopped waiting. Runtime continues. Use /status for progress.")
		case <-tick.C:
			v, e = s.snapshot(parent, r)
			if e != nil {
				return "", e
			}
		}
	}
}
