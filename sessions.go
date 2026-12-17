package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Dedicated channel for the isolated workbench pilot. Never accept arbitrary
// projects, commands, model prompts or paths from a client here.
type SessionRequest struct {
	Source       string `json:"source"`
	Environment  string `json:"environment"`
	Conversation string `json:"conversation"`
	Op           string `json:"op"`
	Run          string `json:"run_id,omitempty"`
	After        int64  `json:"after,omitempty"`
}
type SessionView struct {
	ID       string   `json:"run_id"`
	State    string   `json:"state"`
	Phase    string   `json:"phase"`
	Revision int      `json:"revision"`
	Verified bool     `json:"verified"`
	Cursor   int64    `json:"cursor"`
	Events   []string `json:"events"`
}

func (s SessionRequest) ref() string {
	return digest(jsonBytes([]string{"session-v1", s.Source, s.Environment, s.Conversation}))
}
func (s SessionRequest) validate() error {
	if !one(s.Source, "orca", "t3", "multica") || !safeID.MatchString(s.Environment) || len(s.Conversation) > 512 || strings.TrimSpace(s.Conversation) == "" || strings.ContainsAny(s.Conversation, "\r\n\x00") || s.After < 0 {
		return errors.New("invalid session coordinates")
	}
	if !one(s.Op, "start", "status", "attach", "cancel") || s.Op == "attach" && !safeID.MatchString(s.Run) || s.Op != "attach" && s.Run != "" {
		return errors.New("invalid operation or run reference")
	}
	return nil
}
func (en *Engine) session(ctx context.Context, s SessionRequest) (SessionView, error) {
	var view SessionView
	if err := s.validate(); err != nil {
		return view, err
	}
	if !en.c.DemoSessions || len(en.c.Projects) != 1 || en.c.Projects["demo"] == "" || len(en.c.Roots) != 0 || len(en.c.Nodes) != 0 || len(en.c.Actions["verify"]) == 0 || len(en.c.Checks["verify"]) == 0 {
		return view, errors.New("requires a dedicated demo-only runtime")
	}
	en.mu.Lock()
	defer en.mu.Unlock()
	ref := s.ref()
	var id string
	e := en.store.db.QueryRow(`SELECT run FROM sessions WHERE ref=?`, ref).Scan(&id)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return view, e
	}
	if id == "" {
		switch s.Op {
		case "start":
			q := Request{Project: "demo", Goal: "Verify synthetic interval union", Commander: "manual", Mode: "local", Source: s.Source, Reference: ref, Tasks: []Task{{ID: "verify", Action: "verify", Goal: "Check against integer oracle"}}, Checks: []string{"verify"}}
			r, e := en.createLocked(ctx, q, "session:start:"+ref)
			if e != nil {
				return view, e
			}
			id = r.ID
		case "attach":
			id = s.Run
		default:
			return view, errors.New("no bound run; start or explicitly attach")
		}
		// Both the run creation and binding are replayable after a crash. A completed
		// creation has priority over a later attach until the binding is recovered.
		var original string
		err := en.store.db.QueryRow(`SELECT run FROM commands WHERE key=?`, "session:start:"+ref).Scan(&original)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return view, err
		}
		if original != "" && original != id {
			return view, errors.New("creation already recorded for session")
		}
		r, e := en.store.get(id)
		if e != nil || !isDemoRun(r) {
			return view, errors.New("not a demo session run")
		}
		if e = en.store.bindSession(ref, s.Source, id); e != nil {
			return view, e
		}
	} else if s.Op == "attach" && id != s.Run {
		return view, errors.New("session already bound to another run")
	}
	r, e := en.store.get(id)
	if e != nil {
		return view, e
	}
	if !isDemoRun(r) {
		return view, errors.New("invalid demo run")
	}
	if s.Op == "cancel" && !one(r.State, "cancelled", "cancelling") {
		if r.State == "ready" {
			return view, errors.New("run already approved")
		}
		r, e = en.commandLocked(id, Command{Op: "cancel", Revision: r.Revision, Epoch: r.Epoch}, "session:cancel:"+ref)
		if e != nil {
			return view, e
		}
	}
	view = SessionView{ID: id, State: r.State, Phase: r.Phase, Revision: r.Revision, Cursor: s.After, Events: []string{}}
	x, y := r.latest("verify"), r.latest("@integration")
	view.Verified = one(r.State, "ready", "awaiting_review") && x != nil && y != nil && x.Status == "done" && y.Status == "done" && x.Result.Passed && y.Result.Passed && strings.TrimSpace(x.Result.Text) == "100 cases passed" && strings.TrimSpace(y.Result.Text) == "verify: 100 cases passed"
	ev, e := en.store.events(id, s.After)
	if e != nil {
		return view, e
	}
	for _, v := range ev {
		view.Cursor = v.Seq
		view.Events = append(view.Events, fmt.Sprintf("%d:%s", v.Seq, v.Type))
	}
	return view, nil
}
func isDemoRun(r *Run) bool {
	return r != nil && r.Request.Project == "demo" && r.Request.Commander == "manual" && r.Request.Mode == "local" && len(r.Tasks) == 1 && r.Tasks[0].Action == "verify" && r.Tasks[0].ID == "verify" && len(r.Tasks[0].Write) == 0 && one("verify", r.Request.Checks...)
}
func (s *Store) bindSession(ref, source, id string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("INSERT INTO sessions VALUES(?,?)", ref, id); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT OR IGNORE INTO links VALUES(?,?,?)", source, ref, id); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT INTO events(run,time,type,data) VALUES(?,?,?,?)", id, now(), "session.bound", jsonBytes(object{"source": source})); e != nil {
		return e
	}
	return tx.Commit()
}

// Scoped clients can only submit the built-in test or read their session.
// Cross-workbench attach/cancel require an explicit local operator command.
type demoMCP struct{ source, environment string }

func (d demoMCP) tools() []object {
	return []object{
		{"name": "demo_start", "description": "Start the fixed offline interval test once in this demo chat, or return its existing run. Use the same conversation ID for all turns.", "inputSchema": object{"type": "object", "properties": object{"conversation": object{"type": "string", "minLength": 1}}, "required": []string{"conversation"}, "additionalProperties": false}},
		{"name": "demo_status", "description": "Check the current demo run. Pass the previous cursor as a decimal string in after to resume events.", "inputSchema": object{"type": "object", "properties": object{"conversation": object{"type": "string", "minLength": 1}, "after": object{"type": "string"}}, "required": []string{"conversation"}, "additionalProperties": false}},
	}
}
func (d demoMCP) tool(ctx context.Context, name string, a map[string]string) ([]byte, error) {
	if !one(name, "demo_start", "demo_status") {
		return nil, errors.New("tool not available in demo scope")
	}
	s := SessionRequest{Source: d.source, Environment: d.environment, Conversation: a["conversation"], Op: strings.TrimPrefix(name, "demo_")}
	for k, v := range a {
		if k == "after" && name == "demo_status" {
			n, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				return nil, errors.New("invalid cursor")
			}
			s.After = n
		} else if k != "conversation" {
			return nil, errors.New("unsupported demo argument")
		}
	}
	if e := s.validate(); e != nil {
		return nil, e
	}
	return call(ctx, "demo/session", s, "")
}
func demoCLI(ctx context.Context, args []string) error {
	if len(args) < 3 {
		return errors.New("demo-session SOURCE ENVIRONMENT CONVERSATION OP [RUN_ID|CURSOR] or demo-mcp SOURCE ENVIRONMENT")
	}
	if args[0] == "demo-mcp" && len(args) == 3 && one(args[1], "orca", "multica") && safeID.MatchString(args[2]) {
		return serveMCP(ctx, &demoMCP{args[1], args[2]})
	}
	if args[0] != "demo-session" || len(args) < 5 || len(args) > 6 {
		return errors.New("invalid demo command")
	}
	s := SessionRequest{Source: args[1], Environment: args[2], Conversation: args[3], Op: args[4]}
	if len(args) == 6 {
		if s.Op == "attach" {
			s.Run = args[5]
		} else if s.Op == "status" {
			n, e := strconv.ParseInt(args[5], 10, 64)
			if e != nil {
				return e
			}
			s.After = n
		} else {
			return errors.New("unexpected demo argument")
		}
	}
	if e := s.validate(); e != nil {
		return e
	}
	b, e := call(ctx, "demo/session", s, "")
	if e == nil {
		fmt.Print(string(b))
	}
	return e
}
