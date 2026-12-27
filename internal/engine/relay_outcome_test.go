package engine

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/jyniki/swarm-runtime/internal/routing"
)

func TestRelayConcurrentAdmission(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	id := uid()
	must(t, os.MkdirAll(runDir(id), 0700))
	var proxy Relay
	var sent atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			_, status := proxy.admit(t.Context(), id, 32, Route{})
			if status == 0 {
				sent.Add(1)
			} else if status != http.StatusConflict {
				t.Errorf("unexpected status %d", status)
			}
		})
	}
	wg.Wait()
	if sent.Load() != 1 || countRequests(id) != 1 || len(proxy.snapshot()) != 1 {
		t.Fatal("overlapping generations admitted for one turn")
	}
}

func TestScopedBlockingAttempt(t *testing.T) {
	a := &Attempt{ID: "a", Revision: 2, Epoch: 3, Task: "@plan", Error: "codex: exit status 1", Status: "failed"}
	r := &Run{ID: uid(), State: "blocked", Revision: 2, Epoch: 3, Reason: "@plan: codex: exit status 1", Attempts: []*Attempt{a}}
	view := func() any { return scopedSnapshot(&Grant{Client: "studio"}, runSnapshot{Run: r})["blocking_attempt"] }
	if view() != a.ID {
		t.Fatal("missing current failure")
	}
	for _, status := range []string{"unknown", "superseded", "done"} {
		a.Status = status
		if view() != nil {
			t.Fatal("misattributed", status)
		}
	}
	a.Status = "failed"
	a.Epoch--
	if view() != nil {
		t.Fatal("stale epoch")
	}
	a.Epoch++
	r.Reason = "run deadline reached"
	if view() != nil {
		t.Fatal("unrelated failure")
	}
}

func TestNativeModelFailureBoundToCurrentAttempt(t *testing.T) {
	a := &Attempt{ID: "plan", Task: "@plan", Epoch: 2, Revision: 3, Status: "failed", Error: "PRIVATE"}
	r := &Run{ID: uid(), State: "blocked", Epoch: 2, Revision: 3, Reason: "@plan: PRIVATE", Attempts: []*Attempt{a}}
	check := func(want string) {
		t.Helper()
		view := scopedSnapshot(&Grant{Client: "multica"}, runSnapshot{Run: r})
		got, present := view["model_failure"].(string)
		if got != want || present != (want != "") {
			t.Fatalf("model_failure = %q, want %q", got, want)
		}
	}
	check("")
	for _, code := range []string{"responses_required", "quota_exhausted", "rate_limited", "limit_unspecified", "response_truncated"} {
		a.Result.Routes = []Route{{Failure: "gateway rejected"}, {Failure: code}}
		check(code)
	}
	a.Result.Routes = append(a.Result.Routes, Route{Failure: "PRIVATE"})
	check("unresolved")
	a.Result.Routes = append(a.Result.Routes, Route{Status: 200})
	check("")
	a.Result.Routes = []Route{{Failure: "quota_exhausted"}}
	r.State = "ready"
	check("")
	r.State = "blocked"
	r.Revision++
	check("")
	r.Revision--
	r.Attempts = append(r.Attempts, &Attempt{ID: "new", Task: a.Task, Revision: 3, Epoch: 2, Status: "done"})
	check("")
}

func TestScopedRoutesOmitGatewayIdentifiers(t *testing.T) {
	r := &Run{Attempts: []*Attempt{{Result: Result{Routes: []Route{{Request: "PRIVATE-request", Response: "PRIVATE-response", Failure: "quota_exhausted"}}}}}}
	body := string(jsonBytes(scopedSnapshot(&Grant{Client: "studio"}, runSnapshot{Run: r})))
	if strings.Contains(body, "PRIVATE") || !strings.Contains(body, "quota_exhausted") || r.Attempts[0].Result.Routes[0].Response != "PRIVATE-response" {
		t.Fatal("scoped view exposed private identifiers or changed the original receipt")
	}
}

func TestRelaySplitEventBoundaries(t *testing.T) {
	const created = `data: {"type":"response.created","response":{"id":"resp"}}`
	const complete = `data: {"type":"response.completed","response":{"id":"resp","status":"completed","output":[{"content":[{"type":"output_text","text":"ok"}]}]}}`
	for _, tc := range []struct{ name, event, want, failure string }{
		{"completed", complete + "\r\n\r\n", complete + "\n\n", ""},
		{"quota", "event: error\r\ndata: {\"code\":\r\ndata: \"insufficient_quota\",\"message\":\"PRIVATE\"}\r\r", "", "quota_exhausted"},
		{"incomplete", complete + "\r\n", "", "response_truncated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := "\ufeff" + created + "\r\r" + tc.event
			res := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"Text/Event-Stream; charset=UTF-8"}}, Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(stream)))}
			w := httptest.NewRecorder()
			row := Route{Kind: "controller", Failure: "response_truncated"}
			relayResponse(w, res, &row, testControllerModel, func() {})
			if w.Result().Header.Get("Content-Type") != "text/event-stream" || row.Response != "resp" || row.Failure != tc.failure || w.Body.String() != created+"\n\n"+tc.want {
				t.Errorf("response=%q failure=%q forwarded=%q", row.Response, row.Failure, w.Body.String())
			}
		})
	}
}

func TestRelayOutcome(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	created := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp\",\"model\":\"gpt-6.3-astra\"}}\n\n"
	worker := "data: {\"id\":\"chat\",\"model\":\"deepseek-flash\",\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"
	for _, tc := range []struct {
		name, kind, body, failure string
	}{
		{"EOF after creation", "plan", created, "response_truncated"},
		{"changed ID", "plan", created + `data: {"type":"response.completed","response":{"id":"different","status":"completed"}}` + "\n\n", "response_invalid"},
		{"named error", "plan", created + "event: error\ndata: {\"code\":\"rate_limit_exceeded\",\"message\":\"PRIVATE\"}\n\n", "rate_limited"},
		{"failed even with done", "plan", created + "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp\",\"error\":{\"message\":\"PRIVATE\"}}}\n\ndata: [DONE]\n\n", "response_failed"},
		{"quota", "plan", created + `data: {"type":"error","code":"insufficient_quota","message":"PRIVATE"}` + "\n\n", "quota_exhausted"},
		{"incomplete", "plan", created + `data: {"type":"response.incomplete","response":{"id":"resp","status":"incomplete"}}` + "\n\n", "response_incomplete"},
		{"empty", "plan", created + `data: {"type":"response.completed","response":{"id":"resp","status":"completed","output":[]}}` + "\n\n", "response_empty"},
		{"output", "plan", created + `data: {"type":"response.completed","response":{"id":"resp","status":"completed","output":[{"content":[{"type":"output_text","text":"ok"}]}]}}` + "\n\n", ""},
		{"worker partial", "worker", worker, "response_truncated"},
		{"worker empty", "worker", "data: {\"id\":\"chat\",\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n", "response_empty"},
		{"worker empty call", "worker", worker + "data: {\"id\":\"chat\",\"choices\":[{\"finish_reason\":\"tool_calls\"}]}\n\n", "response_empty"},
		{"worker refused", "worker", worker + "data: {\"error\":{\"code\":\"usage_limit_reached\",\"message\":\"PRIVATE\"}}\n\ndata: [DONE]\n\n", "quota_exhausted"},
		{"worker length", "worker", worker + "data: {\"id\":\"chat\",\"choices\":[{\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n", "response_incomplete"},
		{"worker complete", "worker", worker + "data: {\"id\":\"chat\",\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, tc.body)
			}))
			defer up.Close()
			c := defaults()
			c.Providers = nativeEndpoints(t, up.URL)
			r := &Run{WorkerModel: testWorkerModel, ID: uid(), Request: Request{Goal: "local demo"}, Tasks: []Task{{ID: "test", Action: "jcode"}}}
			must(t, os.MkdirAll(runDir(r.ID), 0700))
			a := &Attempt{ID: uid(), Task: "test", Kind: tc.kind, Node: "local", Status: "failed", Error: "jcode: exit status 1"}
			r.Attempts = []*Attempt{a}
			proxy, err := serveRelay(t.Context(), c, r, a)
			must(t, err)
			defer proxy.close()
			path, group, model := "/responses", c.ControllerGroup, testControllerModel
			if tc.kind == "worker" {
				path, group, model = "/chat/completions", c.WorkerGroup, testWorkerModel
			}
			req, err := http.NewRequestWithContext(t.Context(), "POST", proxy.addr+path, strings.NewReader(fmt.Sprintf(`{"model":%q,"stream":true,"reasoning_effort":"low"}`, group)))
			must(t, err)
			req.Header.Set("Authorization", "Bearer "+proxy.token)
			res, err := http.DefaultClient.Do(req)
			must(t, err)
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			must(t, err)
			if strings.Contains(string(data), "PRIVATE") {
				t.Error("upstream diagnostic leaked to the client")
			}
			a.Result.Routes = proxy.snapshot()
			report := evidenceFor(r)
			if len(report.Rows) != 1 || report.Rows[0].HTTP != 200 || report.Rows[0].Failure != tc.failure || strings.Contains(string(jsonBytes(report)), "PRIVATE") {
				t.Errorf("unexpected outcome %+v", report.Rows)
			}
			if (verifyRoutes(a.Result.Routes, model) == nil) != (tc.failure == "") || r.goalRetryable(a) != (tc.kind == "worker" && tc.failure == "") {
				t.Error("incorrect success or retry eligibility")
			}
			if tc.failure != "" {
				next := req.Clone(t.Context())
				next.Body, err = req.GetBody()
				must(t, err)
				retry, err := http.DefaultClient.Do(next)
				must(t, err)
				defer retry.Body.Close()
				if retry.StatusCode != http.StatusConflict || len(proxy.snapshot()) != 1 || countRequests(r.ID) != 1 {
					t.Error("failed turn allowed another generation")
				}
			}
		})
	}
}

func TestGenerationRejectionsAfterLocalAssessment(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	for _, tc := range []struct {
		status, expected int
		code, failure    string
	}{
		{429, 429, "insufficient_quota", "quota_exhausted"},
		{429, 429, "rate_limit_exceeded", "rate_limited"},
		{429, 429, "", "limit_unspecified"},
		{503, 503, "", "gateway rejected"},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"PRIVATE"}}`, tc.code)
			}))
			defer up.Close()
			c := defaults()
			c.Providers = nativeEndpoints(t, up.URL)
			r := &Run{WorkerModel: testWorkerModel, ID: uid(), Request: Request{Goal: "local demo"}}
			must(t, os.MkdirAll(runDir(r.ID), 0700))
			proxy, err := serveRelay(t.Context(), c, r, &Attempt{ID: uid(), Kind: "worker"})
			must(t, err)
			defer proxy.close()
			req, err := http.NewRequestWithContext(t.Context(), "POST", proxy.addr+"/chat/completions", strings.NewReader(`{"model":"group/swarm-worker","reasoning_effort":"low"}`))
			must(t, err)
			req.Header.Set("Authorization", "Bearer "+proxy.token)
			res, err := http.DefaultClient.Do(req)
			must(t, err)
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			must(t, err)
			if res.StatusCode != tc.expected || strings.Contains(string(data), "PRIVATE") {
				t.Errorf("wrong rejection: %d %s", res.StatusCode, data)
			}
			rows := proxy.snapshot()
			if len(rows) != 1 || rows[0].Status != tc.status || rows[0].Failure != tc.failure || countRequests(r.ID) != 1 {
				t.Fatalf("wrong failure or reservation: %+v", rows)
			}
		})
	}
}

func TestGatewayJSON(t *testing.T) {
	for _, tc := range []struct{ body, failure string }{
		{`{"id":"a","model":"deepseek-flash","choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`, ""},
		{`{"id":"a","model":"deepseek-flash","choices":[{"message":{"content":" "},"finish_reason":"stop"}]}`, "response_empty"},
		{`{"id":"a","model":"deepseek-flash","choices":[{"message":{"tool_calls":[{"function":{"name":"write"}}]},"finish_reason":"tool_calls"}]}`, ""},
		{`{"error":{"code":"rate_limit_exceeded","message":"PRIVATE"}}`, "rate_limited"},
		{`{"error":{"type":"rate_limit_error","code":null}}`, "limit_unspecified"},
		{`{"id":"a","model":"unknown-model"}`, "unexpected upstream model"},
	} {
		row := Route{Kind: "worker", Failure: "response_truncated"}
		w := httptest.NewRecorder()
		relayResponse(w, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}, &row, testWorkerModel, func() {})
		if row.Failure != tc.failure || (w.Body.Len() == 0) != (tc.failure != "") {
			t.Errorf("unexpected JSON outcome %+v", row)
		}
	}
}

func TestEffectiveEffortRequiresCompleteMatchingReceipt(t *testing.T) {
	const worker = `{"id":"w","model":"deepseek-flash","reasoning_effort":"high","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`
	const controller = `{"id":"c","model":"gpt-6.3-astra","reasoning":{"effort":"high"},"status":"completed","output":[{"content":[{"type":"output_text","text":"ok"}]}]}`
	completed := `data: {"type":"response.completed","response":` + controller + "}\n\n"
	delta := `data: {"id":"w","model":"deepseek-flash","choices":[{"delta":{"content":"ok"}}]}` + "\n\n"
	finish := `data: {"id":"w","choices":[{"finish_reason":"stop"}]}` + "\n\n"
	for _, tc := range []struct {
		name, body string
		values     []string
		want       string
	}{
		{"controller", controller, []string{"medium"}, "medium"},
		{"worker", worker, []string{"low"}, "low"},
		{"stream controller", completed, []string{"low"}, "low"},
		{"stream worker", delta + finish, []string{"max"}, "max"},
		{"request echo", controller, nil, "unknown"},
		{"worker echo", worker, nil, "unknown"},
		{"ambiguous", worker, []string{"low", "high"}, "unknown"},
		{"duplicate", worker, []string{"low", "low"}, "unknown"},
		{"list", worker, []string{"low, high"}, "unknown"},
		{"private", worker, []string{"PRIVATE"}, "unknown"},
		{"wrong model", strings.Replace(worker, "deepseek-flash", "other", 1), []string{"low"}, "unknown"},
		{"no model", strings.Replace(worker, "deepseek-flash", "", 1), []string{"low"}, "unknown"},
		{"no ID", strings.Replace(worker, `"id":"w"`, `"id":""`, 1), []string{"low"}, "unknown"},
		{"incomplete", delta, []string{"high"}, "unknown"},
		{"late error", delta + finish + "data: {\"type\":\"error\"}\n\n", []string{"high"}, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := Route{Status: 200, Kind: "worker", Failure: "response_truncated", Sent: "high", Effective: "unknown", Routed: testWorkerModel}
			if strings.Contains(tc.body, "gpt-6.3-astra") {
				row.Kind, row.Routed = "controller", testControllerModel
			}
			header := make(http.Header)
			if strings.HasPrefix(tc.body, "data:") {
				header.Set("Content-Type", "text/event-stream")
			}
			for _, v := range tc.values {
				header.Add("Swarm-Effective-Effort", v)
			}
			last := row
			relayResponse(httptest.NewRecorder(), &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(tc.body))}, &row, row.Routed, func() {
				if row.Failure != "" && row.Effective != "unknown" {
					t.Fatal("premature effort publication")
				}
				last = row
			})
			if row.Effective != tc.want || last.Effective != tc.want || row.Sent != "high" {
				t.Fatalf("receipt: %+v, published %q", row, last.Effective)
			}
		})
	}
}

func TestGatewayLimitEvidence(t *testing.T) {
	for _, tc := range []struct{ raw, failure string }{
		{`{"error":{"type":"rate_limit_error","code":null,"message":"insufficient_quota"}}`, "limit_unspecified"},
		{`{"error":{"type":"rate_limit_error","code":"insufficient_quota"}}`, "quota_exhausted"},
		{`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded"}}`, "rate_limited"},
		{`{"error":{"type":"insufficient_quota","code":"rate_limit_exceeded"}}`, "limit_unspecified"},
		{`{"error":{"type":"rate_limit_exceeded","code":"usage_limit_reached"}}`, "limit_unspecified"},
		{`{"error":{"type":"usage_limit_reached"}}`, "quota_exhausted"},
	} {
		if got := rejectedFailure(http.StatusTooManyRequests, strings.NewReader(tc.raw), routing.ControllerGroup, testControllerModel); got != tc.failure {
			t.Errorf("%s: got %s, want %s", tc.raw, got, tc.failure)
		}
	}
}

func TestControllerRequiresResponses(t *testing.T) {
	const raw = `{"error":{"type":"invalid_request_error","code":null,"message":"OpenAI: gpt-6.3-astra requires Responses for tool calls; this account only supports Chat Completions"}}`
	for _, tc := range []struct {
		status            int
		group, body, want string
	}{
		{400, routing.ControllerGroup, raw, "responses_required"},
		{400, routing.WorkerGroup, raw, "gateway rejected"},
		{400, routing.ControllerGroup, raw + `{}`, "gateway rejected"},
		{400, routing.ControllerGroup, raw + strings.Repeat(" ", 64<<10), "gateway rejected"},
		{400, routing.ControllerGroup, strings.Replace(raw, "Completions", "Completions PRIVATE", 1), "gateway rejected"},
		{400, routing.ControllerGroup, strings.Replace(raw, "null", `"other"`, 1), "gateway rejected"},
		{400, routing.ControllerGroup, strings.Replace(raw, "null", `"insufficient_quota"`, 1), "quota_exhausted"},
		{400, routing.ControllerGroup, strings.Replace(raw, "invalid_request_error", "other", 1), "gateway rejected"},
		{403, routing.ControllerGroup, raw, "gateway rejected"},
		{429, routing.ControllerGroup, raw, "limit_unspecified"},
	} {
		res := &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}
		if got := rejectedFailure(res.StatusCode, res.Body, tc.group, testControllerModel); got != tc.want {
			t.Errorf("%s %d: want %s, got %s", tc.group, tc.status, tc.want, got)
		}
	}
}

func TestGatewayRejection(t *testing.T) {
	if got := rejectedFailure(http.StatusForbidden, strings.NewReader(`{"error":{"message":"quota_exhausted"}}`), routing.ControllerGroup, testControllerModel); got != "gateway rejected" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ code, failure string }{
		{"rate_limit_exceeded", "rate_limited"}, {"insufficient_quota", "quota_exhausted"}, {"", "limit_unspecified"},
	} {
		raw := fmt.Sprintf(`{"error":{"code":%q,"message":"PRIVATE"}}`, tc.code)
		if got := rejectedFailure(http.StatusTooManyRequests, strings.NewReader(raw), routing.ControllerGroup, testControllerModel); got != tc.failure {
			t.Errorf("%s: got %s", tc.code, got)
		}
	}
}
