package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestModelKitMapsByBindingAcrossProtocols(t *testing.T) {
	for model, levels := range map[string][]string{
		"deepseek/deepseek-v4-pro":  {"low", "high", "high", "max"},
		"openai/gpt-6.3-astra":      {"low", "medium", "high", "xhigh"},
		"custom/org/deepseek-flash": {"low", "medium", "high", "xhigh"},
	} {
		t.Run(model, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Model     string
					Reasoning struct{ Effort string }
					Chat      string `json:"reasoning_effort"`
					Options   struct {
						Usage bool `json:"include_usage"`
					} `json:"stream_options"`
				}
				if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Model != modelID(model) {
					t.Error("wrong wire model")
				}
				sent := payload.Chat
				switch r.URL.Path {
				case "/v1/responses":
					if sent != "" {
						t.Error("chat parameter leaked")
					}
					sent = payload.Reasoning.Effort
				case "/v1/chat/completions":
					if payload.Reasoning.Effort != "" || !payload.Options.Usage {
						t.Error("wrong chat options")
					}
				default:
					t.Error("unexpected protocol")
				}
				io.WriteString(w, sent)
			}))
			defer srv.Close()
			ep := nativeEndpoints(t, srv.URL)
			ep.ControllerModel = model
			ep.WorkerModel = model
			for agent, path := range map[string]string{adapter.Codex: "/v1/responses", adapter.Jcode: "/v1/chat/completions"} {
				for i, target := range []string{"low", "medium", "high", "max"} {
					req := adapter.ProviderRequest{Agent: agent, Model: model, Session: "turn", Target: target, Reason: []string{"bounded", "acceptance", "revision", "wide_scope"}[i], Payload: jsonBytes(object{"model": model, "stream": true, "reasoning_effort": "low", "reasoning": object{"effort": "max"}})}
					res, d, err := (nativeProviderAdapter{endpoints: ep}).Generate(t.Context(), req)
					must(t, err)
					data, err := io.ReadAll(res.Body)
					res.Body.Close()
					must(t, err)
					if res.Request.URL.Path != path || d.Mapped != levels[i] || string(data) != levels[i] || d.Sent != levels[i] {
						t.Fatalf("%s %s: %s / %+v", agent, target, data, d)
					}
				}
			}
		})
	}
}

func TestModelKitEvidenceAcrossFrames(t *testing.T) {
	const ctrl = `{"id":"a","model":"deepseek-v4-pro","status":"completed","reasoning":{"effort":"high"},"usage":{"total_tokens":12,"output_tokens_details":{"reasoning_tokens":4}},"output":[{"content":[{"type":"output_text","text":"ok"}]}]}`
	const chat = `{"id":"a","model":"deepseek-v4-pro","choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`
	const usage = `{"id":"a","choices":[],"usage":{"completion_tokens_details":{"reasoning_tokens":0}}}`
	frame := func(s string) string { return "data: " + s + "\n\n" }
	for _, tc := range []struct {
		name, kind, body, source, reported string
		count                              int
	}{
		{"json", "controller", ctrl, "reported", "high", 4},
		{"sse", "controller", frame(`{"type":"response.completed","response":` + ctrl + `}`), "reported", "high", 4},
		{"missing", "worker", frame(chat), "sent", "unknown", -1},
		{"zero", "worker", frame(chat) + frame(usage) + frame("[DONE]"), "sent", "unknown", 0},
		{"negative", "worker", frame(chat) + frame(strings.Replace(usage, ":0", ":-1", 1)), "sent", "unknown", -1},
		{"error", "worker", frame(chat) + frame(usage) + frame(`{"error":{"code":"rate_limit_exceeded"}}`), "sent", "unknown", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const model = "deepseek/deepseek-v4-pro"
			row := Route{Protocol: map[string]string{"worker": "chat/completions", "controller": "responses"}[tc.kind], Kind: tc.kind, Failure: "response_truncated"}
			res := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}
			if strings.HasPrefix(tc.body, "data:") {
				res.Header.Set("Content-Type", "text/event-stream")
			}
			row.recordDecision(adapter.Decision{Target: "medium", Reason: "acceptance", Mapped: "high", Sent: "high", Model: model}, res, nil)
			relayResponse(httptest.NewRecorder(), res, &row, model, func() {})
			var fields map[string]any
			must(t, json.Unmarshal(jsonBytes(row), &fields))
			_, obsoleteEffort := fields["effective_effort"]
			_, obsoleteSource := fields["evidence_source"]
			n, ok := fields["reasoning_tokens"]
			if !ok || (tc.count < 0 && n != nil) || (tc.count >= 0 && n != float64(tc.count)) || fields["reported_effort"] != tc.reported || fields["mapped_effort"] != "high" || fields["verification"] != tc.source || obsoleteEffort || obsoleteSource {
				t.Fatal(fields)
			}
		})
	}
}

func TestRouteRequiresExplicitNullableUsage(t *testing.T) {
	row := Route{Kind: "worker", Model: testWorkerModel, Agent: "jcode", Provider: "deepseek", Protocol: "chat/completions", Target: "medium", Reason: "acceptance", Sent: "high", Routed: testWorkerModel, Served: "deepseek-flash", Status: 200, Turn: 1}
	row.Issue = "none"
	row.Mapped, row.Reported, row.Verification = "high", "unknown", "sent"
	var decoded Route
	messages := row
	messages.Protocol = "messages"
	if !messages.validReasoningEvidence() {
		t.Fatal("valid messages receipt rejected")
	}
	messages.Reported, messages.Verification = "high", "reported"
	if messages.validReasoningEvidence() {
		t.Fatal("messages cannot report a reasoning level")
	}
	data := jsonBytes(row)
	must(t, decode(data, &decoded))
	must(t, verifyRoutes([]Route{decoded}, testWorkerModel, "chat/completions"))
	var fields object
	must(t, json.Unmarshal(data, &fields))
	for _, key := range []string{"agent", "provider", "protocol", "reasoning_tokens", "effort_issue", "mapped_effort", "reported_effort", "verification"} {
		old := fields[key]
		delete(fields, key)
		var candidate Route
		if decode(jsonBytes(fields), &candidate) == nil && verifyRoutes([]Route{candidate}, testWorkerModel, "chat/completions") == nil {
			t.Errorf("accepted missing %s", key)
		}
		fields[key] = old
	}
}

func TestMappingSurvivesUnconfirmedTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected generation") }))
	ep := nativeEndpoints(t, srv.URL)
	srv.Close()
	provider := nativeProviderAdapter{endpoints: ep}
	req := adapter.ProviderRequest{Agent: adapter.Jcode, Model: ep.WorkerModel, Session: "turn", Target: "medium", Reason: "acceptance", Payload: jsonBytes(object{"model": ep.WorkerModel})}
	res, d, err := provider.Generate(t.Context(), req)
	if err == nil {
		res.Body.Close()
		t.Fatal("expected unavailable transport")
	}
	row := Route{Kind: "worker", Agent: adapter.Jcode, Provider: "deepseek", Model: ep.WorkerModel, Protocol: "chat/completions", Requested: "low"}
	row.recordDecision(d, res, err)
	if !row.validReasoningEvidence() || row.Mapped != "high" || row.Sent != "unknown" || row.Routed != "unknown" || row.Verification != "unknown" {
		t.Fatal(row)
	}
	unmapped := row
	unmapped.Mapped, unmapped.Target = "unknown", "max"
	if unmapped.validReasoningEvidence() {
		t.Fatal("unmapped target contradicts reason")
	}
	row.Sent = "high"
	if row.validReasoningEvidence() {
		t.Fatal("unconfirmed transport marked sent")
	}
}

func TestOnlyExplicitEffortRejectionMarksUnsupported(t *testing.T) {
	for _, wire := range []string{"responses", "chat/completions", "messages"} {
		field := map[string]string{"responses": "reasoning.effort", "chat/completions": "reasoning_effort", "messages": "output_config.effort"}[wire]
		for _, tc := range []struct {
			status      int
			param, code string
			unsupported bool
		}{{400, field, "unsupported_parameter", true}, {422, field, "unsupported_parameter", true}, {400, "tools", "unsupported_parameter", false}, {429, field, "unsupported_parameter", false}, {400, field, "invalid_request_error", false}} {
			raw := jsonBytes(object{"error": object{"code": tc.code, "param": tc.param}})
			row := Route{Protocol: wire}
			row.recordDecision(adapter.Decision{Mapped: "high", Sent: "high", Model: testWorkerModel}, &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil)
			if (row.Verification == "unsupported") != tc.unsupported || (row.Failure == "effort_unsupported") != tc.unsupported {
				t.Fatal(wire, tc, row)
			}
		}
	}
}
