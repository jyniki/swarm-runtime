package engine

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJcodeBindingIsolation(t *testing.T) {
	for _, wire := range []string{"responses", "chat/completions", "messages"} {
		t.Run(wire, func(t *testing.T) {
			model := "deepseek/code"
			token := "local-only"
			args, env, err := jcodeTransport(t.TempDir(), "http://127.0.0.1:3000/v1", token, model, wire)
			must(t, err)
			if !strings.Contains(strings.Join(env, " "), "="+token) || strings.Contains(strings.Join(args, " "), token) {
				t.Fatal("bad relay isolation")
			}
			local := args[len(args)-1]
			req := httptest.NewRequest("POST", "/v1/"+wire, nil)
			if wire == "messages" {
				req.Header.Set("X-Api-Key", token)
			} else {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			if !relayAuthorized(req, wire, token) || relayAuthorized(req, wire, "other") {
				t.Fatal("bad relay token")
			}
			raw := jsonBytes(object{"model": local, "tools": []string{"read"}, "service_tier": "priority"})
			body, err := normalizeJcode(raw, model, wire)
			must(t, err)
			var got object
			must(t, json.Unmarshal(body, &got))
			if got["model"] != model || got["tools"] == nil || wire == "responses" && got["service_tier"] != nil {
				t.Fatal(got)
			}
			if _, err := normalizeJcode([]byte(`{"model":"foreign"}`), model, wire); err == nil {
				t.Fatal("foreign model")
			}
		})
	}
}

func TestMessagesRequestedEffort(t *testing.T) {
	raw := []byte(`{"model":"deepseek/code","output_config":{"effort":"low"}}`)
	_, requested, err := relayBody(raw, "deepseek/code", "messages")
	if err != nil || requested != "low" {
		t.Fatal(requested, err)
	}
}
