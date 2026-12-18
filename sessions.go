package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Dedicated channel for the isolated workbench pilot. Never accept arbitrary
// projects, commands, model prompts or paths from a client here.
type SessionRequest struct {
	Event        string `json:"event_id,omitempty"`
	Source       string `json:"source"`
	Environment  string `json:"environment"`
	Conversation string `json:"conversation"`
	Op           string `json:"op"`
	Run          string `json:"run_id,omitempty"`
	After        int64  `json:"after,omitempty"`
}
type SessionView struct {
	History  []string `json:"history,omitempty"`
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
	if !one(s.Op, "start", "new", "use", "history", "status", "attach", "cancel") {
		return errors.New("invalid operation")
	}
	if s.After != 0 && !one(s.Op, "status", "cancel") {
		return errors.New("unexpected cursor")
	}
	if one(s.Op, "new", "use") {
		if s.Event == "" || len(s.Event) > 256 || strings.ContainsAny(s.Event, "\x00\r\n") {
			return errors.New("stable event_id required")
		}
	} else if s.Event != "" {
		return errors.New("unexpected event_id")
	}
	if one(s.Op, "attach", "use") && s.Run == "" || s.Run != "" && (!safeID.MatchString(s.Run) || !one(s.Op, "attach", "use", "cancel", "status")) {
		return errors.New("invalid run reference")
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
	if s.Event != "" {
		var op, previous string
		err := en.store.db.QueryRow("SELECT op,run FROM session_actions WHERE ref=? AND event=?", ref, s.Event).Scan(&op, &previous)
		if err == nil {
			if op != s.Op || s.Op == "use" && previous != s.Run {
				return view, errors.New("event replay with changed action")
			}
			// A delayed duplicate must not overwrite the currently selected run.
			id = previous
		} else if !errors.Is(err, sql.ErrNoRows) {
			return view, err
		} else if s.Op == "use" {
			if e = en.store.bindSession(ref, s.Source, s.Run, "use", s.Event); e != nil {
				return view, e
			}
			id = s.Run
		} else {
			id = ""
		}
	}
	if id == "" {
		switch s.Op {
		case "start", "new":
			key := "session:start:" + ref
			if s.Op == "new" {
				key = "session:new:" + ref + ":" + s.Event
			}
			q := Request{Project: "demo", Goal: "Verify synthetic interval union", Commander: "manual", Mode: "local", Source: s.Source, Reference: ref, Tasks: []Task{{ID: "verify", Action: "verify", Goal: "Check against integer oracle"}}, Checks: []string{"verify"}}
			r, err := en.createLocked(ctx, q, key)
			if err != nil {
				return view, err
			}
			id = r.ID
			// Restore a pre-upgrade pending binding after a crash.
			if s.Op == "start" {
				var known string
				err = en.store.db.QueryRow("SELECT run FROM sessions WHERE ref=?", ref).Scan(&known)
				if errors.Is(err, sql.ErrNoRows) {
					err = en.store.bindSession(ref, s.Source, id, "start", "")
				}
				if err != nil {
					return view, err
				}
			}
		case "attach":
			id = s.Run
			var original string
			err := en.store.db.QueryRow(`SELECT run FROM commands WHERE key=?`, "session:start:"+ref).Scan(&original)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return view, err
			}
			if original != "" && original != id {
				return view, errors.New("creation already recorded for session")
			}
			r, err := en.store.get(id)
			if err != nil || !isDemoRun(r) {
				return view, errors.New("not a demo session run")
			}
			if err = en.store.bindSession(ref, s.Source, id, s.Op, ""); err != nil {
				return view, err
			}
		default:
			return view, errors.New("no bound run; start or explicitly attach")
		}
	} else if s.Run != "" && id != s.Run {
		return view, errors.New("current run changed or session already bound")
	}

	r, e := en.store.get(id)
	if e != nil {
		return view, e
	}
	if !isDemoRun(r) {
		return view, errors.New("invalid demo run")
	}
	if err := en.store.checkCursor(id, s.After); err != nil {
		return view, err
	}
	if s.Op == "cancel" && !one(r.State, "cancelled", "cancelling") {
		if r.State == "ready" {
			return view, errors.New("run already approved")
		}
		r, e = en.commandLocked(id, Command{Op: "cancel", Revision: r.Revision, Epoch: r.Epoch}, "session:cancel:"+ref+":"+id)
		if e != nil {
			return view, e
		}
	}
	view = SessionView{ID: id, State: r.State, Phase: r.Phase, Revision: r.Revision, Cursor: s.After, Events: []string{}}
	if s.Op == "history" {
		rows, err := en.store.db.Query("SELECT run FROM session_history WHERE ref=? ORDER BY seq DESC", ref)
		if err != nil {
			return view, err
		}
		for rows.Next() {
			var h string
			if err = rows.Scan(&h); err != nil {
				rows.Close()
				return view, err
			}
			view.History = append(view.History, h)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return view, err
		}
	}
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
func (s *Store) bindSession(ref, source, id, op, event string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = bindTx(tx, ref, source, id, op, event); e != nil {
		return e
	}
	return tx.Commit()
}
func bindTx(tx *sql.Tx, ref, source, id, op, event string) error {
	if op == "use" {
		var owned string
		if err := tx.QueryRow("SELECT run FROM session_history WHERE ref=? AND run=?", ref, id).Scan(&owned); err != nil {
			return errors.New("run not associated with this session")
		}
	}
	query := "INSERT INTO sessions(ref,run) VALUES(?,?)"
	if one(op, "new", "use") {
		query += " ON CONFLICT(ref) DO UPDATE SET run=excluded.run"
	}
	if _, e := tx.Exec(query, ref, id); e != nil {
		return e
	}
	if _, e := tx.Exec("INSERT OR IGNORE INTO session_history(ref,run) VALUES(?,?)", ref, id); e != nil {
		return e
	}
	if event != "" {
		if _, e := tx.Exec("INSERT INTO session_actions VALUES(?,?,?,?)", ref, event, op, id); e != nil {
			return e
		}
	}
	if _, e := tx.Exec("INSERT OR IGNORE INTO links VALUES(?,?,?)", source, ref, id); e != nil {
		return e
	}
	_, e := tx.Exec("INSERT INTO events(run,time,type,data) VALUES(?,?,?,?)", id, now(), "session.bound", jsonBytes(object{"source": source, "op": op}))
	return e
}

// Scoped clients can only submit the built-in test or read their session.
// Cross-workbench attach/cancel require an explicit local operator command.
type demoMCP struct {
	source, environment string
	hostBound           bool
}

func (d demoMCP) instructions() string {
	const base = "Swarm Demo 仅支持合成测试。用户问进度、状态、结果或验收时，先发现并调用 demo_status；仅明确要求启动时使用 demo_start。查询失败不能用启动替代。"
	if d.hostBound {
		return base + "当前聊天由 Orca 宿主绑定，无需提供代号；无法识别时停止。"
	}
	return base + "沿用本聊天的 conversation，未知时请先确认代号。"
}

func (d demoMCP) tools() []object {
	conversation := object{"type": "string", "minLength": 1, "maxLength": 512, "description": "本聊天的稳定代号，同一聊天续用，不能用标题猜测。"}
	schema := func(props object) object {
		required := []string{"conversation"}
		if d.hostBound {
			delete(props, "conversation")
			required = []string{}
		}
		return object{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	}
	return []object{
		{"name": "demo_start", "title": "启动 Swarm Demo", "description": "Start the fixed offline test or reuse its Run. 仅在明确要求启动或重复提交时调用；查询进度请用 demo_status。", "annotations": object{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}, "inputSchema": schema(object{"conversation": conversation})},
		{"name": "demo_status", "title": "查看 Swarm Demo 进度与验收结果", "description": "Check progress, status and verification of this conversation. 查看进度、状态、Run ID、测试结果、是否完成。只读，不创建任务。查不到绑定时直接报告。", "annotations": object{"readOnlyHint": true, "openWorldHint": false}, "inputSchema": schema(object{"conversation": conversation, "after": object{"type": "string", "pattern": "^[0-9]+$", "description": "可选；上次 cursor 的十进制字符串。首次查询可省略。"}})},
	}
}
func (d demoMCP) tool(ctx context.Context, name string, a map[string]string) ([]byte, error) {
	if !one(name, "demo_start", "demo_status") {
		return nil, errors.New("tool not available in demo scope")
	}
	s := SessionRequest{Source: d.source, Environment: d.environment, Conversation: a["conversation"], Op: strings.TrimPrefix(name, "demo_")}
	if d.hostBound {
		if _, override := a["conversation"]; override {
			return nil, errors.New("host controls the conversation")
		}
		s.Conversation = os.Getenv("SWARM_DEMO_HOST_CHAT")
		if !safeID.MatchString(s.Conversation) {
			return nil, errors.New("no current Orca chat; cannot bind automatically")
		}
	}
	for k, v := range a {
		if k == "after" && name == "demo_status" {
			n, e := parseCursor(v)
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
	if args[0] == "demo-mcp" && one(args[1], "orca", "multica") && safeID.MatchString(args[2]) {
		bound := len(args) == 4 && args[1] == "orca" && args[3] == "--host-chat"
		if len(args) == 3 || bound {
			return serveMCP(ctx, &demoMCP{source: args[1], environment: args[2], hostBound: bound})
		}
	}
	if args[0] != "demo-session" || len(args) < 5 || len(args) > 7 {
		return errors.New("invalid demo command")
	}
	s := SessionRequest{Source: args[1], Environment: args[2], Conversation: args[3], Op: args[4]}
	if s.Op == "use" && len(args) == 7 {
		s.Run = args[5]
		s.Event = args[6]
	} else if len(args) == 7 {
		return errors.New("unexpected argument")
	} else if len(args) == 6 {
		if s.Op == "new" {
			s.Event = args[5]
		} else if s.Op == "attach" || s.Op == "cancel" {
			s.Run = args[5]
		} else if s.Op == "status" {
			n, e := parseCursor(args[5])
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
