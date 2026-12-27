package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/client"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

const acpUnconfirmed = "Swarm receipt unconfirmed. The operation may have taken effect. Use /recover in this thread. Do not resubmit."

func (s *acpService) say(r *acpRecord, text string) error {
	update := acpText("agent", text+"\n")
	r.History = append(r.History, update)
	if e := s.save(r); e != nil {
		return e
	}
	s.notify(r.ID, update)
	return nil
}

type acpView struct {
	SessionView

	Summary  string     `json:"summary,omitempty"`
	Updates  []object   `json:"-"`
	Plan     object     `json:"-"`
	Attempts []*Attempt `json:"-"`
}

func (s *acpService) demoCall(ctx context.Context, r *acpRecord, op, key, value string) (acpView, error) {
	payload := object{"source": "t3", "environment": s.environment, "conversation": r.ID, "op": op}
	if one(op, "status", "cancel") && r.RunID != "" {
		payload["run_id"] = r.RunID
	}
	if op == "status" {
		payload["after"] = r.Cursor
	}
	if one(op, "new", "use", "receipt") {
		payload["event_id"] = key
	}
	if one(op, "use", "attach", "receipt") && value != "" {
		payload["run_id"] = value
	}
	b, e := s.call(ctx, "demo/session", payload, "")
	var v acpView
	if e == nil {
		e = json.Unmarshal(b, &v)
	}
	return v, e
}

func acpRejection(err error) error {
	if errors.Is(err, client.ErrPreflight) {
		return errors.New("Swarm health check failed. Operation not sent.")
	}
	if errors.Is(err, client.ErrContract) {
		return errors.New("Swarm contract or instance mismatch. Operation not sent.")
	}
	var failure *client.HTTPError
	if !errors.As(err, &failure) || problemStatus(failure.Code) != failure.StatusCode {
		return nil
	}
	message, ok := publicErrors[failure.Code]
	if !ok || one(failure.Code, protocol.CodeInternal, protocol.CodeUnknownReceipt, protocol.CodeUnavailable) {
		return nil
	}
	return fmt.Errorf("HTTP %d: %s", failure.StatusCode, message)
}

func (s *acpService) submit(ctx context.Context, r *acpRecord, p *acpPending) (acpView, error) {
	if !s.demo && p.Op != "new" {
		if _, err := s.trustedSnapshot(ctx, r); err != nil {
			return acpView{}, errors.New("Swarm could not verify the run. Command not sent.")
		}
	}
	// Journal before crossing the process boundary.
	r.Pending = p
	if err := s.save(r); err != nil {
		return acpView{}, err
	}
	v, err := s.dispatchPending(ctx, r)
	if err == nil {
		if err = s.confirm(r, v); err != nil {
			return acpView{}, errors.New(acpUnconfirmed)
		}
		return v, nil
	}
	rejection := acpRejection(err)
	if rejection == nil {
		return acpView{}, errors.New(acpUnconfirmed)
	}
	r.Pending = nil
	if e := s.save(r); e != nil {
		return acpView{}, e
	}
	return acpView{}, rejection
}

func (s *acpService) dispatchPending(ctx context.Context, r *acpRecord) (acpView, error) {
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
			b, e = s.call(ctx, "runs", q, p.Key)
		} else {
			b, e = s.call(ctx, "runs/"+r.RunID+"/commands", Command{Op: p.Op, Value: p.Text, Epoch: p.Epoch, Revision: p.Revision}, p.Key)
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
		v.ID, v.State = row.ID, row.State
	}
	return v, nil
}

func (s *acpService) confirm(r *acpRecord, v acpView) error {
	if !acpID.MatchString(v.ID) {
		return errors.New("malformed run receipt")
	}
	confirmed := *r
	if r.RunID != v.ID {
		confirmed.Cursor = 0
	}
	confirmed.RunID = v.ID
	confirmed.Pending = nil
	if e := s.save(&confirmed); e != nil {
		return e
	}
	*r = confirmed
	return nil
}

func (s *acpService) recoverPending(ctx context.Context, r *acpRecord) error {
	p := r.Pending
	var v acpView
	if s.demo {
		op := "status"
		if one(p.Op, "new", "use") {
			op = "receipt"
		}
		view, err := s.demoCall(ctx, r, op, p.Key, p.Text)
		if err != nil {
			return err
		}
		if one(p.Op, "use", "attach") && view.ID != p.Text || p.Op == "cancel" && !one(view.State, "cancelling", "cancelled") {
			return errors.New("demo operation not confirmed")
		}
		v = view
	} else {
		b, err := s.call(ctx, "receipts/"+p.Key, nil, "")
		if err != nil {
			return err
		}
		var rec protocol.Receipt
		if decode(b, &rec) != nil || rec.OperationID != p.Key || rec.Status != "applied" || rec.GoalID == "" || rec.AppliedRevision < 1 || rec.Revision < 1 || rec.Epoch < 1 || p.Op != "new" && rec.RunID != r.RunID {
			return errors.New("invalid operation receipt")
		}
		probe := *r
		if probe.RunID != rec.RunID {
			probe.Cursor = 0
		}
		probe.RunID = rec.RunID
		row, err := s.trustedSnapshot(ctx, &probe)
		if err != nil {
			return err
		}
		if row.Goal == nil || row.Goal.ID != rec.GoalID || row.Goal.Revision < rec.AppliedRevision || row.Epoch < rec.Epoch || row.Revision < rec.Revision {
			return errors.New("operation receipt does not match current goal")
		}
		v.ID = rec.RunID
	}
	return s.confirm(r, v)
}

func (s *acpService) operation(ctx context.Context, r *acpRecord, msg string) (*acpPending, error) {
	p := &acpPending{Key: "acp-" + r.ID + "-" + uid()}
	if r.Pending != nil {
		if msg != "/recover" || s.recoverPending(ctx, r) != nil {
			return nil, errors.New(acpUnconfirmed)
		}
		return &acpPending{Op: "status"}, nil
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
	if p.Op != "status" {
		if _, e = s.submit(parent, r, p); e != nil {
			return "", e
		}
	}
	// The receipt and its Run ID are durable before any follow-up reads.
	// Losing a progress query is not a reason to retry a confirmed mutation.
	v, e := s.snapshot(parent, r)
	if e != nil {
		if p.Op == "status" && text != "/recover" {
			return "", e
		}
		return "end_turn", s.progressUnavailable(r)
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
		complete := one(v.State, "ready", "blocked", "cancelled", "paused", "awaiting_review", "choosing", "waiting")
		if ctx.Err() != nil {
			if parent.Err() != nil {
				return "cancelled", nil
			}
			if !passive && !complete && p.Op != "cancel" {
				stop, e := s.operation(parent, r, "/cancel")
				if e != nil {
					return "", e
				}
				out, e := s.submit(parent, r, stop)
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
				return "end_turn", s.progressUnavailable(r)
			}
		}
	}
}

func (s *acpService) progressUnavailable(r *acpRecord) error {
	return s.say(r, fmt.Sprintf("Swarm run=%s confirmed. Progress unavailable. Use /status; do not resubmit.", r.RunID))
}
