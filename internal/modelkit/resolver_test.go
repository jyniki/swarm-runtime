package modelkit

import (
	"encoding/json"
	"testing"
)

func TestEffortResolution(t *testing.T) {
	for _, tc := range []struct {
		name                string
		frames              []string
		verification, issue string
	}{
		{"none", nil, "sent", "none"},
		{"zero", []string{`{"usage":{"completion_tokens_details":{"reasoning_tokens":0}}}`}, "sent", "none"},
		{"usage", []string{`{"usage":{"completion_tokens_details":{"reasoning_tokens":4}}}`}, "observed", "none"},
		{"impossible", []string{`{"usage":{"completion_tokens_details":{"reasoning_tokens":11}}}`}, "sent", "invalid_usage"},
		{"echo", []string{`{"reasoning_effort":"high"}`}, "reported", "none"},
		{"declared downgrade", []string{`{"reasoning_effort":"low"}`}, "conflict", "none"},
		{"stream drift", []string{`{"reasoning_effort":"high"}`, `{"reasoning_effort":"low"}`}, "conflict", "conflicting_reports"},
		{"invalid", []string{`{"reasoning_effort":42}`}, "sent", "invalid_report"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var o Observation
			for _, s := range tc.frames {
				var m Metadata
				if err := json.Unmarshal([]byte(s), &m); err != nil {
					t.Fatal(err)
				}
				o.Observe(m, true)
			}
			e := o.Resolve("high", "high", 10)
			if e.Verification != tc.verification || e.Issue != tc.issue || !e.Valid("high", 10, true, false) {
				t.Fatalf("%+v", e)
			}
			if tc.name == "zero" && (e.ReasoningTokens == nil || *e.ReasoningTokens != 0) {
				t.Fatal("explicit zero lost")
			}
			e.Verification = "mapped"
			if e.Valid("high", 10, true, false) {
				t.Fatal("accepted obsolete evidence")
			}
		})
	}
}
func TestCapabilityIdentity(t *testing.T) {
	const endpoint = "https://example.net/v1"
	const model = "openai/gpt"
	id := CapabilityID(endpoint, model, "responses")
	if len(id) != 64 || id != CapabilityID(endpoint+"/", model, "responses") {
		t.Fatal(id)
	}
	for _, other := range []string{CapabilityID(endpoint, "openai/gpt2", "responses"), CapabilityID(endpoint, model, "chat/completions"), CapabilityID("https://other.net/v1", model, "responses")} {
		if id == other {
			t.Fatal("cross-binding capability reuse")
		}
	}
}
