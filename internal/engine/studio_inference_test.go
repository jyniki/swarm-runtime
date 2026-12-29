package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const probeID = "6df87e44-3606-4071-848a-ba20bb337a18"

func TestDraftInference(t *testing.T) {
	for _, role := range []string{"controller", "worker"} {
		t.Run(role, func(t *testing.T) {
			t.Setenv("SWARM_CONTROLLER_KEY", "")
			t.Setenv("SWARM_WORKER_KEY", "")
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("X-Client-Request-Id") != probeID {
					t.Error("missing draft correlation")
				}
				w.Header().Set("X-Request-ID", "upstream-private")
				var body map[string]any
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer draft-only" || json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != "vendor/code" || body["stream"] != false {
					t.Error("unexpected draft request")
				}
				if role == "controller" {
					if r.URL.Path != "/v1/responses" || body["input"] != "Reply with exactly OK." || body["max_output_tokens"] != float64(64) || body["store"] != false || body["reasoning"] == nil {
						t.Error("invalid Responses test")
					}
					io.WriteString(w, `{"model":"api/vendor/code","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`)
				} else {
					if r.URL.Path != "/v1/chat/completions" || body["max_tokens"] != float64(64) || body["reasoning_effort"] == nil || string(jsonBytes(body["messages"])) != `[{"content":"Reply with exactly OK.","role":"user"}]` {
						t.Error("invalid chat test")
					}
					w.WriteHeader(429)
					io.WriteString(w, `{"error":{"code":"insufficient_quota"}}`)
				}
			}))
			defer server.Close()
			url := server.URL + "/v1/"
			wire := map[string]string{"controller": "responses", "worker": "chat/completions"}[role]
			args := []string{role, url, "api/vendor/code", wire, probeID, "--confirm"}
			if _, err := draftInference(t.Context(), args); err == nil {
				t.Fatal("missing key")
			}
			t.Setenv("SWARM_"+strings.ToUpper(role)+"_KEY", "draft-only")
			for _, invalid := range [][]string{
				args[:5], {role, url, "api/vendor/code", probeID, "--confirm"},
				{role, url, "api/vendor/code", "--confirm"},
				{role, url, "api/vendor/code", wire, "invalid", "--confirm"},
				{role, url, "api/vendor/code", wire, strings.ToUpper(probeID), "--confirm"},
				append(args, "extra"),
				{role, url, "api/model", wire, probeID, "--yes"},
				{role, url, "unknown/bad", wire, probeID, "--confirm"},
				{role, url, "api/draft-only", wire, probeID, "--confirm"},
				{role, url + "?a=b", "api/model", wire, probeID, "--confirm"},
				{"unknown", url, "api/model", wire, probeID, "--confirm"},
			} {
				if _, err := draftInference(t.Context(), invalid); err == nil || calls.Load() != 0 {
					t.Fatal("invalid draft accepted")
				}
			}
			row, err := draftInference(t.Context(), args)
			var fields map[string]string
			if json.Unmarshal(jsonBytes(row), &fields) != nil || fields["client_request_id"] != probeID || len(fields) != 5 || strings.Contains(string(jsonBytes(row)), "upstream-private") {
				t.Fatal("wrong draft receipt")
			}
			want := map[string]string{"controller": "generated", "worker": "quota_exhausted"}[role]
			if err != nil || row.Status != want || row.Role != role || row.Model != args[2] || row.Protocol != Protocol || calls.Load() != 1 {
				t.Fatal(row, err, calls.Load())
			}
		})
	}
}

func TestStudioInference(t *testing.T) {
	t.Setenv("SWARM_CONTROLLER_KEY", "fixture-controller")
	t.Setenv("SWARM_WORKER_KEY", "fixture-worker")
	const valid = `{"model":"worker","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}]}`
	for _, test := range []struct {
		name       string
		code       int
		body, want string
	}{
		{"generated", 200, valid, "generated"},
		{"qualified model", 200, strings.Replace(valid, "worker", "vendor/worker", 1), "generated"},
		{"different provider", 200, strings.Replace(valid, "worker", "other/worker", 1), "model_mismatch"},
		{"different version", 200, strings.Replace(valid, "worker", "worker-v2", 1), "model_mismatch"},
		{"different model", 200, strings.Replace(valid, "worker", "other", 1), "model_mismatch"},
		{"empty", 200, `{}`, "unknown"},
		{"incomplete", 200, strings.Replace(valid, "stop", "length", 1), "unknown"},
		{"wrong channel", 200, `{"model":"worker","status":"completed","output":[]}`, "unknown"},
		{"error", 200, `{"error":{"message":"private"},` + valid[1:], "unknown"},
		{"quota in success envelope", 200, `{"error":{"code":"insufficient_quota"}}`, "quota_exhausted"},
		{"limit overrides output", 200, `{"error":{"type":"rate_limit_exceeded"},` + valid[1:], "rate_limited"},
		{"payment explicit", 402, `{"error":{"code":"usage_limit_reached"}}`, "quota_exhausted"},
		{"payment unclassified", 402, `{"error":{"message":"insufficient_quota"}}`, "unknown"},
		{"limit on rejected request", 400, `{"error":{"code":"insufficient_quota"}}`, "quota_exhausted"},
		{"rejection without limit", 422, `{"error":{"message":"rate_limit_exceeded"}}`, "rejected"},
		{"conflicting evidence", 422, `{"error":{"code":"rate_limit_exceeded","type":"insufficient_quota"}}`, "limit_unspecified"},
		{"unexpected", 200, strings.Replace(valid, "OK", "private", 1), "unknown"},
		{"oversize", 200, valid + strings.Repeat(" ", 70000), "unknown"},
		{"unauthorized", 401, "private", "unauthorized"}, {"forbidden", 403, "private", "forbidden"},
		{"unknown limit", 429, "private", "limit_unspecified"},
		{"quota", 429, `{"error":{"code":"insufficient_quota","message":"private"}}`, "quota_exhausted"},
		{"rate", 429, `{"error":{"code":"rate_limit_exceeded"}}`, "rate_limited"},
		{"generic", 429, `{"error":{"type":"rate_limit_error","message":"insufficient_quota"}}`, "limit_unspecified"},
		{"conflict", 429, `{"error":{"type":"insufficient_quota","code":"rate_limit_exceeded"}}`, "limit_unspecified"},
		{"oversize limit", 429, `{"error":{"type":"usage_limit_reached"}}` + strings.Repeat(" ", 65536), "limit_unspecified"},
		{"auth takes precedence", 401, `{"error":{"type":"usage_limit_reached"}}`, "unauthorized"},
		{"redirect", 307, "private", "redirect"}, {"invalid", 400, "private", "rejected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("X-Client-Request-Id") != probeID || r.Header.Get("Authorization") != "Bearer fixture-worker" || r.URL.Path != "/v1/chat/completions" {
					t.Error("wrong destination")
				}
				w.Header().Set("Location", "/forward")
				w.WriteHeader(test.code)
				io.WriteString(w, test.body)
			}))
			defer server.Close()
			base := server.URL + "/v1"
			ep := adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", Controller: base, Worker: base, ControllerModel: "vendor/plan", WorkerModel: "vendor/worker"}
			if _, err := (nativeProviderAdapter{endpoints: ep}).checkInference(t.Context(), "other", probeID); err == nil {
				t.Fatal("accepted unknown role")
			}
			if _, err := (nativeProviderAdapter{endpoints: ep}).checkInference(t.Context(), "worker", ""); err == nil {
				t.Fatal("missing client ID accepted")
			}
			row, err := (nativeProviderAdapter{endpoints: ep}).checkInference(t.Context(), "worker", probeID)
			if err != nil || row.Status != test.want || calls.Load() != 1 || row.Model != ep.WorkerModel || row.Role != "worker" {
				t.Fatal(row, err, calls.Load())
			}
		})
	}
}

func TestControllerGenerationIdentity(t *testing.T) {
	for _, tc := range []struct{ model, want string }{
		{"api/team/plan", "generated"}, {"team/plan", "generated"},
		{"other/team/plan", "model_mismatch"}, {"plan", "model_mismatch"}, {"", "unknown"},
	} {
		body := `{"status":"completed","model":"` + tc.model + `","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
		if got := inferenceStatus(resp, "responses", "api/team/plan"); got != tc.want {
			t.Errorf("model %q: got %s, want %s", tc.model, got, tc.want)
		}
	}
}

func TestDraftSlowGenerationOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("delayed inference")
	}
	t.Setenv("SWARM_WORKER_KEY", "fixture-worker")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(8 * time.Second):
			io.WriteString(w, `{"model":"worker","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}]}`)
		}
	}))
	defer server.Close()
	args := []string{"worker", server.URL + "/v1", "vendor/worker", "chat/completions", probeID, "--confirm"}
	row, err := draftInference(t.Context(), args)
	if err != nil || row.Status != "generated" || calls.Load() != 1 {
		t.Fatal(row, err, calls.Load())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	row, err = draftInference(ctx, args)
	if err != nil || row.Status != "timeout" || calls.Load() != 2 {
		t.Fatal(row, err, calls.Load())
	}
}

func TestStudioInferenceTimeout(t *testing.T) {
	t.Setenv("SWARM_CONTROLLER_KEY", "fixture-controller")
	t.Setenv("SWARM_WORKER_KEY", "fixture-worker")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Client-Request-Id") != probeID {
			t.Error("missing timeout correlation")
		}
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	base := server.URL + "/v1"
	ep := adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", Controller: base, Worker: base, ControllerModel: "vendor/plan", WorkerModel: "vendor/worker"}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if row, err := (nativeProviderAdapter{endpoints: ep}).checkInference(ctx, "controller", probeID); err != nil || row.Status != "timeout" {
		t.Fatal(row, err)
	}
}

func TestWorkerDraftProtocol(t *testing.T) {
	t.Setenv("SWARM_WORKER_KEY", "fixture-worker")
	for _, tc := range []struct{ wire, base, path, model, reply string }{
		{"responses", "/v1", "/v1/responses", "demo/code", `{"model":"code","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`},
		{"messages", "/anthropic", "/anthropic/v1/messages", "deepseek/code", `{"type":"message","model":"code","role":"assistant","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"..."},{"type":"text","text":"OK"}]}`},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Error(r.URL.Path)
				}
				io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			args := []string{"worker", srv.URL + tc.base, tc.model, tc.wire, probeID, "--confirm"}
			row, err := draftInference(t.Context(), args)
			if err != nil || row.Status != "generated" {
				t.Fatal(row, err)
			}
		})
	}
}

func TestInferenceRejectsSpecificEffortParameter(t *testing.T) {
	for wire, param := range map[string]string{"responses": "reasoning.effort", "chat/completions": "reasoning_effort", "messages": "output_config.effort"} {
		for field, want := range map[string]string{param: "effort_unsupported", "other": "rejected"} {
			body := `{"error":{"code":"unsupported_parameter","param":"` + field + `"}}`
			resp := &http.Response{StatusCode: 422, Body: io.NopCloser(strings.NewReader(body))}
			if got := inferenceStatus(resp, wire, "deepseek/test"); got != want {
				t.Errorf("%s %s: got %s", wire, field, got)
			}
		}
	}
}
