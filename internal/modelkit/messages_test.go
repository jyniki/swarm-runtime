package modelkit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMessagesWire(t *testing.T) {
	p, err := Resolve("deepseek/deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{"low": "low", "medium": "high", "high": "high", "max": "max"} {
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(`{"model":"ignored","messages":[{"role":"user","content":"OK"}],"max_tokens":100,"tools":[{"name":"read"}],"stream":true,"stream_options":{},"reasoning":{"effort":"low"},"reasoning_effort":"max","thinking":{"type":"disabled","budget_tokens":10},"output_config":{"effort":"low"}}`), &payload); err != nil {
			t.Fatal(err)
		}
		if target == "low" {
			payload["stream"] = json.RawMessage(`false`)
		}
		wire, err := p.Encode("messages", target, payload)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(wire.Body, &got); err != nil {
			t.Fatal(err)
		}
		if wire.Path != "/v1/messages" || wire.Mapped != want || string(got["model"]) != `"deepseek-flash"` || string(got["thinking"]) != `{"type":"enabled"}` || string(got["output_config"]) != `{"effort":"`+want+`"}` || string(got["stream"]) != string(payload["stream"]) || string(got["messages"]) != `[{"role":"user","content":"OK"}]` || string(got["max_tokens"]) != "100" || string(got["tools"]) != `[{"name":"read"}]` || got["reasoning_effort"] != nil || got["reasoning"] != nil || got["stream_options"] != nil {
			t.Fatalf("%s: %+v %s", target, wire.Path, wire.Body)
		}
	}
	other, _ := Resolve("openai/gpt-6.3-astra")
	if _, err := other.Encode("messages", "low", map[string]json.RawMessage{}); err == nil {
		t.Fatal("non-DeepSeek profile accepted")
	}
}

func TestMessagesEndpoint(t *testing.T) {
	const official = "https://api.deepseek.com/anthropic"
	const model = "deepseek/deepseek-flash"
	for _, bad := range []string{"http://api.deepseek.com/anthropic", "https://api.deepseek.com.other/anthropic", "https://api.deepseek.com:443/anthropic", "https://example.org/anthropic", "http://localhost:0/anthropic", "http://localhost:65536/anthropic", "http://localhost/anthropic?", "http://other@127.0.0.1/anthropic", "http://localhost/%61nthropic", "http://localhost/v1", official + "//", official + "#"} {
		if ValidMessagesEndpoint(bad) || MatchesOfficialSource("DEEPSEEK_API_KEY", bad, model) {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, good := range []string{official, official + "/", "http://127.0.0.1:8080/anthropic", "https://[::1]:8123/anthropic/", "http://localhost/anthropic"} {
		if !ValidMessagesEndpoint(good) {
			t.Errorf("rejected %s", good)
		}
	}
	if !MatchesOfficialSource("DEEPSEEK_API_KEY", official, model) || MatchesOfficialSource("DEEPSEEK_API_KEY", official, "openai/gpt") || MatchesOfficialSource("OPENAI_API_KEY", official, model) || MatchesOfficialSource("DEEPSEEK_API_KEY", "http://localhost/anthropic", model) {
		t.Fatal("incorrect credential binding")
	}
}

func TestMessagesPost(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/anthropic/v1/messages" || r.Header.Get("X-Api-Key") != "fixture" || r.Header.Get("Authorization") != "" || r.Header.Get("Anthropic-Version") != "2023-06-01" || r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("X-Client-Request-Id") != "check" {
			t.Error("wrong messages request")
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	res, err := Post(t.Context(), srv.URL+"/anthropic/", "/v1/messages", "fixture", "text/event-stream", []byte(`{}`), "check")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("redirect status %d", res.StatusCode)
	}
	if r, err := Post(t.Context(), srv.URL+"/v1", "/v1/messages", "fixture", "application/json", nil, ""); err == nil {
		r.Body.Close()
		t.Fatal("wrong path accepted")
	}
}
