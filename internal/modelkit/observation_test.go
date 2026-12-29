package modelkit

import (
	"encoding/json"
	"testing"
)

func TestSeparateProtocolEvidence(t *testing.T) {
	var obs Observation
	for _, frame := range []string{
		`{"reasoning":"private text","reasoning_effort":"medium","usage":{"completion_tokens_details":{"reasoning_tokens":3},"output_tokens_details":{"reasoning_tokens":9}}}`,
		`{"usage":{"completion_tokens_details":{"reasoning_tokens":4}}}`,
	} {
		var metadata Metadata
		if err := json.Unmarshal([]byte(frame), &metadata); err != nil {
			t.Fatal(err)
		}
		obs.Observe(metadata, true)
	}
	e, _ := obs.Resolve("high", "high", 11, nil)
	if e.Reported != "medium" || e.Source != "conflict" || e.Issue != "invalid_usage" || e.ReasoningTokens != nil {
		t.Fatalf("conflicting token counts must not be merged: %+v", e)
	}
	if e.Valid("high", "unknown", 11, false, false) {
		t.Fatal("accepted report on failed stream")
	}
}
