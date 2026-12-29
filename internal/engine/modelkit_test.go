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
		{"missing", "worker", frame(chat), "mapped", "unknown", -1},
		{"zero", "worker", frame(chat) + frame(usage) + frame("[DONE]"), "usage", "unknown", 0},
		{"negative", "worker", frame(chat) + frame(strings.Replace(usage, ":0", ":-1", 1)), "mapped", "unknown", -1},
		{"error", "worker", frame(chat) + frame(usage) + frame(`{"error":{"code":"rate_limit_exceeded"}}`), "mapped", "unknown", -1},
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
			n, ok := fields["reasoning_tokens"]
			if !ok || (tc.count < 0 && n != nil) || (tc.count >= 0 && n != float64(tc.count)) || fields["reported_effort"] != tc.reported || fields["mapped_effort"] != "high" || fields["evidence_source"] != tc.source || row.Effective != "unknown" {
				t.Fatal(fields)
			}
		})
	}
}

func TestRouteRequiresExplicitNullableUsage(t *testing.T) {
	row := Route{Kind: "worker", Model: testWorkerModel, Agent: "jcode", Provider: "deepseek", Protocol: "chat/completions", Target: "medium", Reason: "acceptance", Sent: "high", Effective: "unknown", Routed: testWorkerModel, Served: "deepseek-flash", Status: 200, Turn: 1}
	row.Mapped, row.Reported, row.Source = "high", "unknown", "mapped"
	var decoded Route
	data := jsonBytes(row)
	must(t, decode(data, &decoded))
	must(t, verifyRoutes([]Route{decoded}, testWorkerModel, "chat/completions"))
	var fields object
	must(t, json.Unmarshal(data, &fields))
	for _, key := range []string{"agent", "provider", "protocol", "reasoning_tokens", "mapped_effort", "reported_effort", "evidence_source", "effective_effort"} {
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
	if !row.validEffectiveEffort() || row.Mapped != "high" || row.Sent != "unknown" || row.Effective != "unknown" || row.Routed != "unknown" || row.Source != "mapped" {
		t.Fatal(row)
	}
	row.Sent = "high"
	if row.validEffectiveEffort() {
		t.Fatal("unconfirmed transport marked sent")
	}
}
