package engine

// Agent Client Protocol stdio adapter. The adapter owns presentation and
// transcript replay. Only swarmd creates runs or decides how work is executed.
import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/pkg/client"
)

type acpOptions struct {
	project, root, environment string
	instance                   string
	demo                       bool
	wait                       time.Duration
}

func acp(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("acp", flag.ContinueOnError)
	var o acpOptions
	fs.BoolVar(&o.demo, "demo", false, "fixed synthetic verification only")
	fs.StringVar(&o.project, "project", "", "registered runtime project (trusted mode)")
	fs.StringVar(&o.environment, "environment", "local", "trusted client namespace")
	fs.DurationVar(&o.wait, "wait", 15*time.Minute, "maximum wait for updates; timing out leaves the run active")
	allow := fs.Bool("allow-runs", false, "allow prompts to start model-backed runs in the explicitly named project")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || o.wait <= 0 || !safeID.MatchString(o.environment) {
		return errors.New("invalid ACP options")
	}
	if o.demo {
		if *allow || o.project != "" {
			return errors.New("--demo cannot be combined with a general runtime")
		}
		o.project = "demo"
	} else if !*allow || !safeID.MatchString(o.project) {
		return errors.New("choose --demo, or --project NAME --allow-runs on a trusted runtime")
	}
	cfg, err := config()
	if err != nil {
		return err
	}
	if cfg.DemoSessions != o.demo || cfg.Projects[o.project] == "" {
		return errors.New("ACP project must be explicitly registered in a matching runtime")
	}
	if o.demo && (len(cfg.Projects) != 1 || len(cfg.Nodes) > 0 || len(cfg.Roots) > 0) {
		return errors.New("--demo requires a private demo-only instance")
	}
	o.instance = cfg.Instance
	o.root, err = resolve(ctx, cfg, o.project)
	if err != nil {
		return err
	}
	return serveACP(ctx, o, os.Stdin, os.Stdout)
}

type acpRequest struct {
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type acpParams struct {
	ProtocolVersion int    `json:"protocolVersion"`
	SessionID       string `json:"sessionId"`
	CWD             string `json:"cwd"`
	ModelID         string `json:"modelId"`
	Prompt          []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"prompt"`
}
type acpService struct {
	permitMu sync.Mutex
	permits  map[string]chan bool
	acpOptions
	output   *json.Encoder
	sendMu   sync.Mutex
	activeMu sync.Mutex
	active   map[string]context.CancelFunc
	wg       sync.WaitGroup
	// Owned by the request reader, never by a running prompt.
	loaded      map[string]bool
	initialized bool
}

func serveACP(ctx context.Context, o acpOptions, input io.Reader, output io.Writer) error {
	ctx, stop := context.WithCancel(ctx)
	s := acpService{acpOptions: o, permits: map[string]chan bool{}, output: json.NewEncoder(output), loaded: map[string]bool{}, active: map[string]context.CancelFunc{}}
	defer func() { stop(); s.wg.Wait() }()
	sc := bufio.NewScanner(input)
	sc.Buffer(make([]byte, 1024), MaxPayload)
	// Allow SIGTERM to stop an idle server blocked on a pipe.
	if c, ok := input.(io.ReadCloser); ok {
		unregister := context.AfterFunc(ctx, func() { _ = c.Close() })
		defer unregister()
	}
	for sc.Scan() {
		if ctx.Err() != nil {
			return nil
		}
		var q acpRequest
		if json.Unmarshal(sc.Bytes(), &q) != nil {
			s.fail(nil, -32700, "Invalid JSON")
			continue
		}
		if q.JSONRPC == "2.0" && q.Method == "" && q.ID != nil && (q.Result != nil || q.Error != nil) {
			s.permissionReply(q)
			continue
		}
		if q.JSONRPC != "2.0" || q.Method == "" {
			s.fail(q.ID, -32600, "Invalid request")
			continue
		}
		var p acpParams
		if len(q.Params) > 0 && json.Unmarshal(q.Params, &p) != nil {
			if q.ID != nil {
				s.fail(q.ID, -32602, "Invalid parameters")
			}
			continue
		}
		if q.Method == "session/cancel" {
			s.activeMu.Lock()
			if cancel := s.active[p.SessionID]; cancel != nil {
				cancel()
			}
			s.activeMu.Unlock()
			if q.ID != nil {
				s.reply(q.ID, object{})
			}
			continue
		}
		if q.ID == nil {
			continue
		}
		if !s.initialized && q.Method != "initialize" {
			s.fail(q.ID, -32002, "Initialize first")
			continue
		}
		switch q.Method {
		case "initialize":
			if p.ProtocolVersion < 1 {
				s.fail(q.ID, -32602, "ACP protocol version 1 required")
				continue
			}
			s.initialized = true
			s.reply(q.ID, object{"protocolVersion": 1, "agentInfo": object{"name": "swarm", "title": "Swarm Runtime", "version": Version}, "authMethods": []any{}, "agentCapabilities": object{"loadSession": true, "promptCapabilities": object{"image": false, "audio": false, "embeddedContext": false}}})
		case "session/new", "session/load":
			if err := s.open(ctx, q, p); err != nil {
				s.fail(q.ID, -32602, err.Error())
			}
		case "session/set_model":
			if !s.loaded[p.SessionID] || p.ModelID != "swarm" {
				s.fail(q.ID, -32602, "Unknown session or model")
				continue
			}
			s.reply(q.ID, object{})
		case "session/prompt":
			if !s.loaded[p.SessionID] {
				s.fail(q.ID, -32602, "Unknown or unbound session")
				continue
			}
			var texts []string
			for _, part := range p.Prompt {
				if part.Type != "text" {
					texts = nil
					break
				}
				texts = append(texts, part.Text)
			}
			text := acpUserText(strings.Join(texts, "\n"))
			if text == "" || len(text) > 16000 {
				s.fail(q.ID, -32602, "Expected 1-16000 bytes of text")
				continue
			}
			s.start(ctx, q.ID, p.SessionID, text)
		default:
			s.fail(q.ID, -32601, "Unsupported ACP method")
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return sc.Err()
}
func (s *acpService) send(msg object) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	_ = s.output.Encode(msg)
}
func (s *acpService) reply(id json.RawMessage, value any) {
	s.send(object{"jsonrpc": "2.0", "id": id, "result": value})
}
func (s *acpService) fail(id json.RawMessage, code int, msg string) {
	s.send(object{"jsonrpc": "2.0", "id": id, "error": object{"code": code, "message": msg}})
}
func (s *acpService) notify(sid string, u object) {
	s.send(object{"jsonrpc": "2.0", "method": "session/update", "params": object{"sessionId": sid, "update": u}})
}

// Transcripts are scoped by the operator-supplied project, environment and
// resolved root. The wire session ID is never interpreted as a path.
var acpID = regexp.MustCompile(`^[0-9a-f]{24}$`)

type acpRecord struct {
	Format     string      `json:"format"`
	Instance   string      `json:"instance"`
	Scope      string      `json:"scope"`
	ID         string      `json:"session_id"`
	RunID      string      `json:"run_id,omitempty"`
	Cursor     int64       `json:"cursor"`
	History    []object    `json:"history"`
	Pending    *acpPending `json:"pending,omitempty"`
	toolStatus map[string]string
	planDigest string
}
type acpPending struct {
	Key      string `json:"key"`
	Op       string `json:"op"`
	Text     string `json:"text"`
	Epoch    int    `json:"epoch"`
	Revision int    `json:"revision"`
}

func (s *acpService) scope() string {
	return digest(jsonBytes([]any{s.environment, s.project, s.root, s.demo}))
}
func (s *acpService) path(sid string) string {
	return filepath.Join(home(), "acp", s.scope(), sid+".json")
}
func (s *acpService) admin() (*client.Client, error) {
	token, err := os.ReadFile(tokenFile())
	if err != nil || auth.Instance(strings.TrimSpace(string(token))) != s.instance {
		return nil, client.ErrContract
	}
	return client.NewAdmin(address(), string(token))
}
func (s *acpService) call(ctx context.Context, route string, payload any, key string) ([]byte, error) {
	c, err := s.admin()
	if err != nil {
		return nil, err
	}
	return c.Call(ctx, route, payload, key)
}
func (s *acpService) validPending(r *acpRecord) bool {
	p := r.Pending
	if p == nil {
		return true
	}
	suffix, ok := strings.CutPrefix(p.Key, "acp-"+r.ID+"-")
	if !ok || !acpID.MatchString(suffix) {
		return false
	}
	if s.demo {
		return one(p.Op, "start", "new", "cancel") && p.Text == "" || one(p.Op, "use", "attach") && acpID.MatchString(p.Text)
	}
	if p.Op == "new" {
		return strings.TrimSpace(p.Text) != ""
	}
	return r.RunID != "" && p.Epoch > 0 && p.Revision > 0 && (one(p.Op, "pause", "resume", "cancel") && p.Text == "" || p.Op == "message" && strings.TrimSpace(p.Text) != "")
}
func (s *acpService) lease(sid string) (func(), error) {
	if !acpID.MatchString(sid) {
		return nil, errors.New("invalid session ID")
	}
	p := s.path(sid)
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(p+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("session is active in another client")
	}
	return func() { f.Close() }, nil
}
func (s *acpService) read(sid string) (*acpRecord, error) {
	if _, err := s.admin(); err != nil {
		return nil, err
	}
	b, e := os.ReadFile(s.path(sid))
	r := &acpRecord{Cursor: -1}
	if e != nil || decode(b, r) != nil || r.Format != Protocol || r.Instance != s.instance || r.Scope != s.scope() ||
		r.ID != sid || r.RunID != "" && !acpID.MatchString(r.RunID) || r.Cursor < 0 || r.History == nil || !s.validPending(r) {
		return nil, errors.New("session not found or incompatible with current Runtime")
	}
	return r, nil
}
func (s *acpService) save(r *acpRecord) error {
	if _, err := s.admin(); err != nil {
		return err
	}
	return atomicFile(s.path(r.ID), jsonBytes(r))
}
func (s *acpService) open(ctx context.Context, q acpRequest, p acpParams) error {
	sid := p.SessionID
	creating := q.Method == "session/new"
	if creating {
		sid = uid()
	} else {
		delete(s.loaded, sid)
	}
	result := object{"models": object{"currentModelId": "swarm", "availableModels": []object{{"modelId": "swarm", "name": "Swarm"}}}}
	if !filepath.IsAbs(p.CWD) {
		return errors.New("absolute working directory required")
	}
	root, e := filepath.EvalSymlinks(p.CWD)
	if e != nil || root != s.root {
		// Discovery clients may probe a different directory to read the model
		// catalogue. Such probes never gain a session capable of submitting work.
		if !creating {
			return errors.New("cwd does not match configured project")
		}
		result["sessionId"] = sid
		s.reply(q.ID, result)
		return nil
	}
	unlock, e := s.lease(sid)
	if e != nil {
		return e
	}
	defer unlock()
	if creating {
		if e = s.save(&acpRecord{ID: sid, Format: Protocol, Instance: s.instance, Scope: s.scope(), History: []object{}}); e != nil {
			return e
		}
		result["sessionId"] = sid
	} else {
		r, e := s.read(sid)
		if e != nil {
			return e
		}
		if _, e := s.call(ctx, "health", nil, ""); e != nil {
			return client.ErrContract
		}
		for _, entry := range r.History {
			s.notify(sid, entry)
		}
		if r.Pending != nil {
			s.notify(sid, acpText("agent", "An operation has no confirmed receipt. Use /recover to check it without resubmitting.\n"))
		}
	}
	s.loaded[sid] = true
	s.reply(q.ID, result)
	return nil
}
func acpText(who, text string) object {
	return object{"sessionUpdate": who + "_message_chunk", "content": object{"type": "text", "text": text}}
}
func (s *acpService) start(parent context.Context, id json.RawMessage, sid, text string) {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if _, ok := s.active[sid]; ok {
		s.fail(id, -32000, "Previous prompt is still running")
		return
	}
	unlock, e := s.lease(sid)
	if e != nil {
		s.fail(id, -32000, e.Error())
		return
	}
	r, e := s.read(sid)
	if e != nil {
		unlock()
		s.fail(id, -32602, e.Error())
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.active[sid] = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		// Disconnection cancels client waiting, never a still-running Swarm job.
		stop, err := s.turn(parent, ctx, r, text)
		s.activeMu.Lock()
		defer s.activeMu.Unlock()
		delete(s.active, sid)
		unlock()
		if parent.Err() != nil {
			return
		}
		if err != nil {
			s.fail(id, -32603, trim(fmt.Sprint(err), 500))
			return
		}
		s.reply(id, object{"stopReason": stop})
	}()
}

// T3 includes host metadata and linking policy around the current user turn.
// Admit only an unambiguous wrapper; never scan tool metadata for commands.
func acpUserText(raw string) string {
	const notice = "[T3 Code: this message came through T3 Code's tools, not from the user typing in this chat.]"
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), notice))
	if !strings.HasPrefix(text, "<t3_code_instructions>") {
		return text
	}
	if strings.Count(text, "<user_request>") != 1 || strings.Count(text, "</user_request>") != 1 {
		return ""
	}
	_, rest, _ := strings.Cut(text, "<user_request>")
	request, _, ok := strings.Cut(rest, "</user_request>")
	if !ok {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(request), notice))
}
