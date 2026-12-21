package workers

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestFailedWorkerRetainsOnlyCounters(t *testing.T) {
	var d JcodeDiagnostic
	text, session := d.Observe([]byte(`{"type":"tool_done","error":"private-error"}
{"type":"done","session_id":"private-session","text":"private-text"}`), ChildStatus(-9))
	raw, err := json.Marshal(d)
	if err != nil || bytes.Contains(raw, []byte("private")) || text != "" || session != "" || !d.Valid() || d.Signal != 9 || d.ToolErrors != 1 || d.DoneEvents != 1 {
		t.Fatal("unexpected failure evidence")
	}
}
