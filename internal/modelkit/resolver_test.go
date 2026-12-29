package modelkit

import (
	"encoding/json"
	"testing"
)

func TestEffortResolution(t *testing.T) {
	for _, tc := range []struct {
		name               string
		frames             []string
		header             []string
		source, issue, eff string
	}{
		{"none", nil, nil, "sent", "none", "unknown"},
		{"zero", []string{`{"usage":{"completion_tokens_details":{"reasoning_tokens":0}}}`}, nil, "sent", "none", "unknown"},
		{"usage", []string{`{"usage":{"completion_tokens_details":{"reasoning_tokens":4}}}`}, nil, "observed", "none", "unknown"},
		{"impossible", []string{`{"usage":{"completion_tokens_details":{"reasoning_tokens":11}}}`}, nil, "sent", "invalid_usage", "unknown"},
		{"echo", []string{`{"reasoning_effort":"high"}`}, nil, "reported", "none", "unknown"},
		{"declared downgrade", []string{`{"reasoning_effort":"low"}`}, nil, "conflict", "none", "unknown"},
		{"stream drift", []string{`{"reasoning_effort":"high"}`, `{"reasoning_effort":"low"}`}, []string{"high"}, "conflict", "conflicting_reports", "high"},
		{"invalid", []string{`{"reasoning_effort":42}`}, nil, "sent", "invalid_report", "unknown"},
		{"repeated", nil, []string{"high", "high"}, "sent", "invalid_confirmation", "unknown"},
		{"downgrade", nil, []string{"low"}, "conflict", "none", "low"},
		{"confirmed", nil, []string{"high"}, "confirmed", "none", "high"},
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
			e, eff := o.Resolve("high", "high", 10, tc.header)
			if e.Source != tc.source || e.Issue != tc.issue || eff != tc.eff || !e.Valid("high", eff, 10, true, false) {
				t.Fatalf("%+v effective %s", e, eff)
			}
			if tc.name == "zero" && (e.ReasoningTokens == nil || *e.ReasoningTokens != 0) {
				t.Fatal("explicit zero lost")
			}
			e.Source = "mapped"
			if e.Valid("high", eff, 10, true, false) {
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
