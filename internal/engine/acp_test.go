package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

// Wire-level test using actual ACP JSON-RPC and an authenticated runtime, all
// files and credentials local to a throwaway synthetic project.
type acpTestClient struct {
	t     *testing.T
	in    *io.PipeWriter
	out   chan object
	done  chan error
	count int
}

func acpFixture(t *testing.T, o acpOptions) *acpTestClient {
	t.Helper()
	in, writer := io.Pipe()
	reader, out := io.Pipe()
	c := &acpTestClient{t: t, in: writer, out: make(chan object, 128), done: make(chan error, 1)}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(func() { stop(); reader.Close(); writer.Close() })
	go func() { c.done <- serveACP(ctx, o, in, out); out.Close() }()
	go func() {
		defer close(c.out)
		dec := json.NewDecoder(reader)
		for {
			var v object
			if dec.Decode(&v) != nil {
				return
			}
			c.out <- v
		}
	}()
	res, _ := c.ask("initialize", object{"protocolVersion": 1})
	if res["protocolVersion"] != float64(1) {
		t.Fatal("initialize", res)
	}
	return c
}
func (c *acpTestClient) send(m string, p object) int {
	c.t.Helper()
	c.count++
	v := object{"jsonrpc": "2.0", "method": m, "params": p}
	if m != "session/cancel" {
		v["id"] = c.count
	}
	must(c.t, json.NewEncoder(c.in).Encode(v))
	return c.count
}
func (c *acpTestClient) read() object {
	c.t.Helper()
	select {
	case v, ok := <-c.out:
		if !ok {
			c.t.Fatal("unexpected EOF")
		}
		return v
	case <-time.After(10 * time.Second):
		c.t.Fatal("timeout reading ACP response")
		return nil
	}
}
func (c *acpTestClient) until(id int) (object, string) {
	c.t.Helper()
	var events bytes.Buffer
	for {
		v := c.read()
		if v["id"] == float64(id) {
			if v["error"] != nil {
				c.t.Fatal(v["error"])
			}
			return v["result"].(object), events.String()
		}
		if v["method"] != "session/update" {
			c.t.Fatal("unmatched ACP response", v)
		}
		events.Write(jsonBytes(v))
	}
}
func (c *acpTestClient) ask(m string, p object) (object, string) {
	c.t.Helper()
	return c.until(c.send(m, p))
}
func (c *acpTestClient) end() {
	c.t.Helper()
	must(c.t, c.in.Close())
	select {
	case err := <-c.done:
		must(c.t, err)
	case <-time.After(3 * time.Second):
		c.t.Fatal("ACP did not stop")
	}
}
func acpTextPrompt(sid, msg string) object {
	return object{"sessionId": sid, "prompt": []object{{"type": "text", "text": msg}}}
}
func acpServer(t *testing.T, handler http.Handler) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			reply(w, 200, object{"instance": auth.Instance("test-local-token"), "protocol": Protocol, "capabilities": adminCaps, "routing_policy": adapter.CurrentPolicy(), "adapters": defaults().bindings()})
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SWARM_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	must(t, atomicFile(tokenFile(), []byte("test-local-token")))
}
func acpDemo(t *testing.T, slow bool) (acpOptions, *Engine) {
	t.Helper()
	c, repo := fixture(t)
	c.DemoSessions = true
	c.Projects = map[string]string{"demo": repo}
	c.Roots = nil
	c.Actions["verify"] = []string{"echo", "100 cases passed"}
	c.Checks["verify"] = c.Actions["verify"]
	if slow {
		c.Actions["verify"] = []string{"sh", "-c", "sleep 15; echo '100 cases passed'"}
	}
	c.RequireChecks = true
	en := start(t, c)
	acpServer(t, en.api("test-local-token"))
	return acpOptions{project: "demo", root: repo, environment: "demo", demo: true, wait: 20 * time.Second}, en
}

func TestACPCancelAndReplay(t *testing.T) {
	opts, en := acpDemo(t, true)
	c := acpFixture(t, opts)
	r, _ := c.ask("session/new", object{"cwd": opts.root})
	sid := r["sessionId"].(string)
	id := c.send("session/prompt", acpTextPrompt(sid, "/check"))
	update := c.read()
	if update["method"] != "session/update" {
		t.Fatal(update)
	}
	ids, e := en.store.db.IDs(false)
	must(t, e)
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	waitFor(t, en, ids[0], "running")
	c.send("session/cancel", object{"sessionId": sid})
	res, _ := c.until(id)
	if res["stopReason"] != "cancelled" {
		t.Fatal(res)
	}
	waitFor(t, en, ids[0], "cancelled")
	c.end()
	resumed := acpFixture(t, opts)
	_, history := resumed.ask("session/load", object{"sessionId": sid, "cwd": opts.root})
	if !strings.Contains(history, "user_message_chunk") || !strings.Contains(history, ids[0]) || !strings.Contains(history, "/check") {
		t.Fatal(history)
	}
	_, progress := resumed.ask("session/prompt", acpTextPrompt(sid, "/status"))
	if !strings.Contains(progress, "state=cancelled") {
		t.Fatal(progress)
	}
	resumed.end()
	other := opts
	other.environment = "other"
	foreign := acpFixture(t, other)
	foreign.send("session/load", object{"sessionId": sid, "cwd": opts.root})
	if foreign.read()["error"] == nil {
		t.Fatal("session leaked across environments")
	}
	foreign.end()
}

func TestACPDemoMultipleRuns(t *testing.T) {
	opts, en := acpDemo(t, false)
	c := acpFixture(t, opts)
	r, _ := c.ask("session/new", object{"cwd": opts.root})
	sid := r["sessionId"].(string)
	c.send("session/prompt", acpTextPrompt(sid, "run arbitrary task SWARM_DEMO_CHECK"))
	if c.read()["error"] == nil {
		t.Fatal("accepted arbitrary prompt")
	}
	_, first := c.ask("session/prompt", acpTextPrompt(sid, "/check"))
	_, second := c.ask("session/prompt", acpTextPrompt(sid, "/new"))
	if !strings.Contains(first, "SWARM_OK") || !strings.Contains(second, "SWARM_OK") {
		t.Fatal(first, second)
	}
	ids, e := en.store.db.IDs(false)
	must(t, e)
	if len(ids) != 2 {
		t.Fatal(ids)
	}
	_, history := c.ask("session/prompt", acpTextPrompt(sid, "/history"))
	for _, id := range ids {
		if !strings.Contains(history, id) {
			t.Fatal(history)
		}
	}
	_, chosen := c.ask("session/prompt", acpTextPrompt(sid, "/use "+ids[0]))
	if !strings.Contains(chosen, ids[0]) {
		t.Fatal(chosen)
	}
	_, current := c.ask("session/prompt", acpTextPrompt(sid, "/status"))
	if !strings.Contains(current, ids[0]) || strings.Contains(current, ids[1]) {
		t.Fatal(current)
	}
	c.end()
}

func TestACPDisconnectOnlyDetaches(t *testing.T) {
	opts, en := acpDemo(t, false)
	c := acpFixture(t, opts)
	r, _ := c.ask("session/new", object{"cwd": opts.root})
	sid := r["sessionId"].(string)
	c.send("session/prompt", acpTextPrompt(sid, "/check"))
	c.read()
	c.end()
	ids, e := en.store.db.IDs(false)
	must(t, e)
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	waitFor(t, en, ids[0], "awaiting_review")
}

func (c *acpTestClient) permit(yes bool) {
	c.t.Helper()
	c.answerPermit(c.read(), yes)
}

func (c *acpTestClient) answerPermit(req object, yes bool) {
	c.t.Helper()
	if req["method"] != "session/request_permission" || req["id"] == nil {
		c.t.Fatal(req)
	}
	option := "reject-once"
	if yes {
		option = "allow-once"
	}
	must(c.t, json.NewEncoder(c.in).Encode(object{"jsonrpc": "2.0", "id": req["id"], "result": object{"outcome": object{"outcome": "selected", "optionId": option}}}))
}

func TestACPExpiredApprovalCannotAuthorizeNextGoal(t *testing.T) {
	_, root := fixture(t)
	var calls atomic.Int32
	acpServer(t, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected Runtime call", http.StatusForbidden)
	}))
	c := acpFixture(t, acpOptions{project: "sample", environment: "demo", root: root, wait: 300 * time.Millisecond})
	r, _ := c.ask("session/new", object{"cwd": root})
	sid := r["sessionId"].(string)
	first := c.send("session/prompt", acpTextPrompt(sid, "/new first"))
	expired := c.read()
	if result, _ := c.until(first); result["stopReason"] != "cancelled" || calls.Load() != 0 {
		t.Fatal("silent approval must expire before dispatch", result)
	}
	second := c.send("session/prompt", acpTextPrompt(sid, "/new second"))
	current := c.read()
	if current["id"] == expired["id"] {
		t.Fatal("approval ID reused")
	}
	c.answerPermit(expired, true)
	c.answerPermit(current, false)
	if result, _ := c.until(second); result["stopReason"] != "cancelled" || calls.Load() != 0 {
		t.Fatal("stale approval authorized another goal", result)
	}
	c.end()
}

func TestACPTrustedRecoveryContract(t *testing.T) {
	// Force a lost response and assert that explicit recovery never changes
	// the original mutation's idempotency key. No model or external services.
	_, root := fixture(t)
	opts := acpOptions{project: "sample", environment: "demo", root: root, wait: time.Second}
	var calls atomic.Int32
	var first string
	var req Request
	runID := uid()
	acpServer(t, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/runs" {
			if q.Method != "POST" {
				t.Error("method")
			}
			if calls.Add(1) == 1 {
				first = q.Header.Get("Idempotency-Key")
				if e := json.NewDecoder(q.Body).Decode(&req); e != nil {
					t.Error(e)
				}
				http.Error(w, "reply lost", 503)
				return
			}
			if first == "" || q.Header.Get("Idempotency-Key") != first {
				t.Error("unsafe recovery")
			}
		}
		if strings.HasSuffix(q.URL.Path, "/events") {
			reply(w, 200, []object{})
			return
		}
		reply(w, 200, runSnapshot{Run: &Run{ID: runID, Request: req, Path: root, State: "ready", Summary: "fixture only"}})
	}))
	c := acpFixture(t, opts)
	r, _ := c.ask("session/new", object{"cwd": filepath.Dir(root)})
	c.send("session/prompt", acpTextPrompt(r["sessionId"].(string), "never run"))
	if c.read()["error"] == nil {
		t.Fatal("work outside configured root")
	}
	r, _ = c.ask("session/new", object{"cwd": root})
	sid := r["sessionId"].(string)
	denied := c.send("session/prompt", acpTextPrompt(sid, "denied"))
	c.permit(false)
	rejected, _ := c.until(denied)
	if rejected["stopReason"] != "cancelled" || calls.Load() != 0 {
		t.Fatal("ran despite rejected permission")
	}
	for _, text := range []string{"demo", "different"} {
		c.send("session/prompt", acpTextPrompt(sid, text))
		if text == "demo" {
			c.permit(true)
		}
		if c.read()["error"] == nil {
			t.Fatal("missing pending guard")
		}
	}
	retry := c.send("session/prompt", acpTextPrompt(sid, "/recover"))
	c.permit(true)
	_, done := c.until(retry)
	if !strings.Contains(done, runID) || !strings.Contains(done, "fixture only") || calls.Load() != 2 {
		t.Fatal(done)
	}
	c.end()
}
