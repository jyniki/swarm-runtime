package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
)

// A pool is shared by overlapping local jobs in a single Run. No socket,
// persisted account, default provider or on-disk session is reused across Runs.
var sharedJcode = struct {
	sync.Mutex
	active   map[string]*jPool
	starting map[string]*poolStartup
}{active: make(map[string]*jPool), starting: make(map[string]*poolStartup)}

type poolStartup struct {
	ready chan struct{}
	err   error
}

type jPool struct {
	dir, socket, key string
	refs             int
	slots            chan struct{}
	routes           sync.Map // random, one-use session marker -> relay; never forwarded upstream
	cancel           context.CancelFunc
	processes        sync.WaitGroup
	gateway          *http.Server
}

func acquireJcode(ctx context.Context, runID string, c Config) (*jPool, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sharedJcode.Lock()
		if p := sharedJcode.active[runID]; p != nil {
			p.refs++
			sharedJcode.Unlock()
			return p, nil
		}
		if pending := sharedJcode.starting[runID]; pending != nil {
			sharedJcode.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-pending.ready:
				if pending.err != nil && !errors.Is(pending.err, context.Canceled) && !errors.Is(pending.err, context.DeadlineExceeded) {
					return nil, pending.err
				}
				// The initiating worker may already have left. Re-check the
				// registry under lock before taking a reference.
				continue
			}
		}
		pending := &poolStartup{ready: make(chan struct{})}
		sharedJcode.starting[runID] = pending
		sharedJcode.Unlock()

		p, err := startJcodePool(ctx, c)
		sharedJcode.Lock()
		delete(sharedJcode.starting, runID)
		if err == nil {
			p.refs = 1
			sharedJcode.active[runID] = p
		}
		pending.err = err
		close(pending.ready)
		sharedJcode.Unlock()
		return p, err
	}
}
func (p *jPool) release(runID string) {
	sharedJcode.Lock()
	p.refs--
	last := p.refs == 0
	if last {
		delete(sharedJcode.active, runID)
	}
	sharedJcode.Unlock()
	if last {
		p.shutdown()
	}
}
func (p *jPool) shutdown() {
	p.cancel()
	if p.gateway != nil {
		_ = p.gateway.Close()
	}
	p.processes.Wait()
	_ = os.RemoveAll(p.dir)
}

const routePrefix = "[swarm-local-route:"

func (p *jPool) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if q.Method != "POST" || q.URL.Path != "/v1/chat/completions" || subtle.ConstantTimeCompare([]byte(q.Header.Get("Authorization")), []byte("Bearer "+p.key)) != 1 {
		http.Error(w, "invalid transport", 403)
		return
	}
	body, e := io.ReadAll(http.MaxBytesReader(w, q.Body, 16<<20))
	if e != nil {
		http.Error(w, "invalid body", 400)
		return
	}
	var request struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if json.Unmarshal(body, &request) != nil || len(request.Messages) == 0 || request.Messages[0].Role != "system" {
		http.Error(w, "no route", 403)
		return
	}
	var system string
	if json.Unmarshal(request.Messages[0].Content, &system) != nil || !strings.HasPrefix(system, routePrefix) {
		http.Error(w, "unattributed request denied", 403)
		return
	}
	marker, _, ok := strings.Cut(system, "]")
	if !ok {
		http.Error(w, "no route", 403)
		return
	}
	marker += "]"
	v, ok := p.routes.Load(marker)
	if !ok || bytes.Count(body, []byte(marker)) != 1 {
		http.Error(w, "invalid session", 403)
		return
	}
	relay := v.(*Relay)
	clean := bytes.Replace(body, []byte(marker), nil, 1)
	q.Body = io.NopCloser(bytes.NewReader(clean))
	q.ContentLength = int64(len(clean))
	q.Header.Set("Authorization", "Bearer "+relay.token)
	relay.srv.Handler.ServeHTTP(w, q)
}

func startJcodePool(ctx context.Context, c Config) (*jPool, error) {
	// Keep macOS socket paths short even if the workstation has a long TMPDIR.
	dir, e := os.MkdirTemp("/tmp", "swarm-jc-")
	if e != nil {
		return nil, e
	}
	background, cancel := context.WithCancel(context.WithValue(context.Background(), managedJob{}, true))
	p := &jPool{dir: dir, socket: filepath.Join(dir, "api.sock"), key: uid() + uid(), cancel: cancel, slots: make(chan struct{}, 4)}
	ok := false
	defer func() {
		if !ok {
			p.shutdown()
		}
	}()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	p.gateway = &http.Server{Handler: p, ReadHeaderTimeout: 4 * time.Second}
	go p.gateway.Serve(l)
	text := fmt.Sprintf("[providers.magpie]\ntype=\"openai-compatible\"\nbase_url=\"http://%s/v1\"\napi_key_env=\"SWARM_PROXY\"\ndefault_model=%q\nsupports_reasoning_effort=true\n", l.Addr(), c.WorkerGroup)
	if e = atomicFile(filepath.Join(dir, "config.toml"), []byte(text)); e != nil {
		return nil, e
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "JCODE_HOME=" + dir, "JCODE_NO_TELEMETRY=1", "XDG_CONFIG_HOME=" + dir + "/config", "NO_PROXY=127.0.0.1", "SWARM_PROXY=" + p.key, "LANG=en_US.UTF-8"}
	daemon := filepath.Join(dir, "jcode.sock")
	for _, cmd := range []struct {
		args   []string
		socket string
	}{{[]string{"serve"}, daemon}, {[]string{"api-bridge", "--api-socket", p.socket}, p.socket}} {
		args := append([]string{"jcode", "--no-update", "--no-serverless", "--socket", daemon, "--provider-profile", "magpie", "--model", c.WorkerGroup, "--tools", c.JcodeTools}, cmd.args...)
		p.processes.Add(1)
		exit := make(chan error, 1)
		go func() { defer p.processes.Done(); _, err := execute(background, dir, env, nil, args...); exit <- err }()
		deadline := time.Now().Add(8 * time.Second)
		for {
			info, err := os.Stat(cmd.socket)
			if err == nil && info.Mode()&os.ModeSocket != 0 {
				break
			}
			if time.Now().After(deadline) {
				return nil, errors.New("private Jcode socket timed out")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case err = <-exit:
				return nil, fmt.Errorf("Jcode exited before initialization: %v", err)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	ok = true
	return p, nil
}

type jFrame struct {
	Ev      string `json:"ev"`
	SID     string `json:"session_id"`
	Session struct {
		SID string `json:"session_id"`
		Dir string `json:"working_dir"`
	} `json:"session"`
	Text    string `json:"text"`
	Code    string `json:"code"`
	Reply   int    `json:"reply_to"`
	Success bool   `json:"success"`
}

// Offsets from shared worker entry, not wall times. Only fixed stage names are
// recorded. A successful write of a cleanup request does not prove its receipt.
type SharedTrace struct {
	Offsets map[string]int64 `json:"offset_us"`
	Failure string           `json:"failed_stage,omitempty"`
	Code    string           `json:"failure_code,omitempty"`
	Archive string           `json:"archive,omitempty"`
}

// Keep protocol diagnostics bounded. Neither a provider's error text nor an
// arbitrary code from the bridge belongs in a persisted Run.
func sharedErrorCode(f jFrame) string {
	if f.Ev == "turn_stopped" {
		return "turn_stopped"
	}
	switch f.Code {
	case "internal", "invalid_request", "busy", "not_found", "session_not_found", "cancelled", "timeout":
		return f.Code
	}
	return "unclassified"
}

// Unsolicited runtime_info and model_info may arrive after turn_done. Only
// the reply to this archive request confirms that the bridge accepted it.
func archiveReply(s *bufio.Scanner, sid string, id int) string {
	for range 64 {
		if !s.Scan() {
			if e, ok := s.Err().(net.Error); ok && e.Timeout() {
				return "timeout"
			}
			return "unconfirmed"
		}
		var f jFrame
		if json.Unmarshal(s.Bytes(), &f) != nil || (f.SID != "" && f.SID != sid) {
			return "invalid_reply"
		}
		if f.Reply != id {
			continue
		}
		switch f.Ev {
		case "ok":
			return "acknowledged"
		case "error":
			return "rejected"
		default:
			return "invalid_reply"
		}
	}
	return "unconfirmed"
}

func jcodeShared(ctx context.Context, c Config, r *Run, wd, tools, prompt string, relay *Relay, trace *SharedTrace) (string, string, []Route, error) {
	start := time.Now()
	trace.Offsets = make(map[string]int64)
	mark := func(stage string) { trace.Offsets[stage] = time.Since(start).Microseconds() }
	defer func() {
		relay.mu.Lock()
		defer relay.mu.Unlock()
		if !relay.firstSend.IsZero() {
			trace.Offsets["first_send"] = relay.firstSend.Sub(start).Microseconds()
		}
		mark("returned")
	}()
	trace.Failure = "acquire"
	if _, err := exec.LookPath("jcode"); err != nil {
		return "", "", nil, err
	}
	pool, err := acquireJcode(ctx, r.ID, c)
	if err != nil {
		return "", "", nil, err
	}
	defer pool.release(r.ID)
	mark("acquired")
	trace.Failure = "queue"
	select {
	case pool.slots <- struct{}{}:
		defer func() { <-pool.slots }()
	case <-ctx.Done():
		return "", "", nil, ctx.Err()
	}
	mark("admitted")
	trace.Failure = "dial"
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", pool.socket)
	if err != nil {
		return "", "", nil, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
	defer stop()
	marker := routePrefix + uid() + "]"
	pool.routes.Store(marker, relay)
	defer pool.routes.Delete(marker)
	s := bufio.NewScanner(conn)
	s.Buffer(make([]byte, 16384), 16<<20)
	enc := json.NewEncoder(conn)
	sid := ""
	id := 0
	var reply strings.Builder
	send := func(kind string, params map[string]any) error {
		id++
		params["v"] = 1
		params["id"] = id
		params["req"] = kind
		if sid != "" {
			params["session_id"] = sid
		}
		return enc.Encode(params)
	}
	expect := func(event string) (jFrame, error) {
		for s.Scan() {
			if err := ctx.Err(); err != nil {
				return jFrame{}, err
			}
			var f jFrame
			if e := json.Unmarshal(s.Bytes(), &f); e != nil {
				return f, e
			}
			if f.SID != "" && sid != "" && f.SID != sid {
				return f, errors.New("Jcode cross-session event")
			}
			if f.Ev == "error" || f.Ev == "turn_stopped" {
				trace.Code = sharedErrorCode(f)
				return f, fmt.Errorf("Jcode %s %s during %s", f.Ev, trace.Code, event)
			}
			if event == "turn_done" && f.SID == sid && f.Ev == "message_accepted" && (f.Reply == 0 || f.Reply == id) {
				if _, seen := trace.Offsets["message_accepted"]; !seen {
					mark("message_accepted")
				}
			}
			if f.Ev == event && (f.Reply == id || event == "turn_done" && f.Reply == 0 && f.SID == sid) {
				return f, nil
			}
			if event == "turn_done" && f.SID == sid && one(f.Ev, "text_delta", "text_replace") {
				if f.Ev == "text_replace" {
					reply.Reset()
				}
				if reply.Len() < 8192 {
					reply.WriteString(trimRaw(f.Text, 8192-reply.Len()))
				}
			}
		}
		if ctx.Err() != nil {
			return jFrame{}, ctx.Err()
		}
		if e := s.Err(); e != nil {
			return jFrame{}, e
		}
		return jFrame{}, io.ErrUnexpectedEOF
	}
	exchange := func(req, ev string, args map[string]any) (jFrame, error) {
		trace.Failure = req
		mark(req)
		if e := send(req, args); e != nil {
			return jFrame{}, e
		}
		return expect(ev)
	}
	if _, err = exchange("hello", "hello_ok", map[string]any{"min_version": 1, "max_version": 1, "client": "swarm-runtime"}); err != nil {
		return "", "", nil, err
	}
	f, err := exchange("create_session", "attached", map[string]any{"working_dir": wd, "tool_allowlist": strings.Split(tools, ","), "system_prompt": marker + "You are an isolated Swarm coding worker. Follow the current task and repository instructions. Only access the assigned working directory. Never delegate or contact other agents."})
	if err != nil {
		return "", "", nil, err
	}
	sid = f.Session.SID
	mark("attached")
	trace.Failure = "validate_session"
	actual, e1 := filepath.EvalSymlinks(f.Session.Dir)
	expected, e2 := filepath.EvalSymlinks(wd)
	if sid == "" || e1 != nil || e2 != nil || actual != expected {
		return "", "", nil, errors.New("Jcode attached to unexpected directory")
	}
	defer func() {
		// Keep the slot until acknowledgement, but never retry a completed
		// inference or turn a cleanup failure into a second execution.
		deadline := time.Now().Add(400 * time.Millisecond)
		_ = conn.SetWriteDeadline(deadline)
		if ctx.Err() != nil && send("cancel", map[string]any{}) == nil {
			mark("cancel_sent")
		}
		if send("archive_session", map[string]any{}) != nil {
			trace.Archive = "send_failed"
			return
		}
		mark("archive_sent")
		trace.Archive = "unconfirmed"
		if ctx.Err() == nil && conn.SetReadDeadline(deadline) == nil {
			trace.Archive = archiveReply(s, sid, id)
			if trace.Archive == "acknowledged" {
				mark("archive_ack")
			}
		}
	}()
	f, err = exchange("send_message", "turn_done", map[string]any{"content": prompt})
	if err == nil {
		mark("turn_done")
		trace.Failure = "verify_turn"
	}
	rows := relay.snapshot()
	enrich(ctx, c, rows)
	if err == nil {
		err = verifyRoutes(rows, routing.WorkerModel)
	}
	if err == nil && (!f.Success || len(rows) == 0) {
		err = errors.New("Jcode shared session lacks verified successful turn")
	}
	if err == nil {
		trace.Failure = ""
	}
	return trim(reply.String(), 8000), sid, rows, err
}
func trimRaw(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
