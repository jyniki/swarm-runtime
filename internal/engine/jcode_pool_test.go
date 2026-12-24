package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSharedArchiveCorrelation(t *testing.T) {
	for name, tc := range map[string]struct{ frames, want string }{
		"tail events": {`{"ev":"model_info","session_id":"A"}
{"ev":"ok","reply_to":3}
{"ev":"ok","reply_to":4}`, "acknowledged"},
		"stale":     {`{"ev":"ok","reply_to":3}`, "unconfirmed"},
		"foreign":   {`{"ev":"ok","reply_to":4,"session_id":"B"}`, "invalid_reply"},
		"error":     {`{"ev":"error","reply_to":4}`, "rejected"},
		"truncated": {`{"ev":"ok"`, "invalid_reply"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := archiveReply(bufio.NewScanner(strings.NewReader(tc.frames)), "A", 4); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	if sharedErrorCode(jFrame{Ev: "error", Code: "internal: private text"}) != "unclassified" {
		t.Fatal("unexpected upstream text in trace")
	}
}

func TestSharedGate(t *testing.T) {
	p := &jPool{key: "local"}
	var calls int
	marker := routePrefix + "abc]"
	p.routes.Store(marker, &Relay{token: "test", srv: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("route authentication")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || strings.Contains(string(jsonBytes(body)), marker) {
			t.Error("route marker leak")
		}
	})}})
	for _, prompt := range []string{"unknown", marker + marker, routePrefix + "wrong]", marker + "test"} {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"messages":[{"role":"system","content":%q}]}`, prompt)))
		req.Header.Set("Authorization", "Bearer local")
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		if prompt != marker+"test" && rec.Code != 403 {
			t.Fatal("wrong route accepted")
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
func TestSharedCancellation(t *testing.T) {
	if os.Getenv("SWARM_TEST_JCODE") != "1" {
		t.Skip("set SWARM_TEST_JCODE=1 for isolated daemon test")
	}
	c, _ := fixture(t)
	c.JcodeTools = "write"
	r := &Run{ID: uid(), Request: Request{Goal: "demo goal"}}
	must(t, os.MkdirAll(runDir(r.ID), 0700))
	entered := make(chan string, 2)
	release := make(chan struct{})
	var once sync.Once
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if answerClassifier(t, w, q, "1") {
			return
		}
		var raw map[string]any
		_ = json.NewDecoder(q.Body).Decode(&raw)
		text := string(jsonBytes(raw["messages"]))
		if strings.Contains(text, "case-A") == strings.Contains(text, "case-B") {
			t.Error("foreign marker")
			w.WriteHeader(400)
			return
		}
		name := "B"
		if strings.Contains(text, "case-A") {
			name = "A"
		}
		entered <- name
		select {
		case <-release:
		case <-q.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"reply-"+name+"\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"test\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer stub.Close()
	defer once.Do(func() { close(release) })
	c.Providers = nativeEndpoints(t, stub.URL)
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	ctxA, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		name, text string
		err        error
		trace      SharedTrace
	}
	results := make(chan outcome, 2)
	for _, name := range []string{"A", "B"} {
		wd := filepath.Join(runDir(r.ID), name)
		must(t, os.Mkdir(wd, 0700))
		sub := ctx
		if name == "A" {
			sub = ctxA
		}
		relay, e := serveRelay(sub, c, r, &Attempt{ID: name})
		must(t, e)
		defer relay.close()
		go func() {
			var trace SharedTrace
			text, _, e := jcodeShared(sub, c, r.ID, wd, c.JcodeTools, "case-"+name, relay, &trace)
			results <- outcome{name, text, e, trace}
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case result := <-results:
			t.Fatalf("worker finished early: %+v", result)
		case <-ctx.Done():
			t.Fatal("workers never overlapped")
		}
	}
	cancel()
	first := <-results
	if first.name != "A" || !errors.Is(first.err, context.Canceled) {
		t.Fatalf("unexpected cancellation %+v", first)
	}
	once.Do(func() { close(release) })
	second := <-results
	if second.err != nil || second.text != "reply-B" {
		t.Fatalf("sibling interrupted %+v", second)
	}
	if first.trace.Failure != "send_message" || second.trace.Failure != "" {
		t.Fatalf("incorrect stage: %+v %+v", first.trace, second.trace)
	}
	if first.trace.Archive != "unconfirmed" || second.trace.Archive != "acknowledged" {
		t.Fatalf("incorrect archive results: %+v %+v", first.trace, second.trace)
	}
	for _, stage := range []string{"message_accepted", "archive_ack"} {
		if _, ok := second.trace.Offsets[stage]; !ok {
			t.Fatalf("missing %s: %+v", stage, second.trace)
		}
	}
	for _, result := range []outcome{first, second} {
		last := "turn_done"
		if result.name == "A" {
			last = "cancel_sent"
		}
		var previous int64
		for _, stage := range []string{"acquired", "admitted", "hello", "create_session", "attached", "send_message", "first_send", last, "archive_sent", "returned"} {
			at, ok := result.trace.Offsets[stage]
			if !ok || at < previous {
				t.Fatalf("unexpected %s trace at %s: %+v", result.name, stage, result.trace)
			}
			previous = at
		}
	}
	sharedJcode.Lock()
	defer sharedJcode.Unlock()
	if sharedJcode.active[r.ID] != nil {
		t.Fatal("pool retained")
	}
}
