package workers

import (
	"bytes"
	"encoding/json"
	"strings"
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

func TestWriteCallsRequireCompleteIndependentEvents(t *testing.T) {
	start := `{"type":"tool_start","id":"private-id","name":"write"}` + "\n"
	exec := `{"type":"tool_exec","id":"private-id","name":"write"}` + "\n"
	finish := `{"type":"tool_done","id":"private-id","name":"write","error":null,"output":"private-output"}` + "\n"
	end := `{"type":"done","text":"wrote twice"}` + "\n"
	one := start + exec + finish
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{one + end, 1},
		{one + strings.ReplaceAll(one, "private-id", "another") + end, 2},
		{one + one + end, 0},
		{one + exec + end, 0},
		{start + finish + exec + end, 0},
		{exec + finish + end, 0},
		{start + exec + strings.Replace(finish, "private-id", "other", 1) + end, 0},
		{strings.Replace(one, "write", "read", 1) + end, 0},
		{strings.Replace(one, "null", `"failed"`, 1) + end, 0},
		{strings.Replace(one, `"error":null,`, "", 1) + end, 0},
		{one + "invalid\n" + end, 0},
		{one + end + end, 0},
		{end + one, 0},
		{one, 0},
	} {
		var d JcodeDiagnostic
		d.Observe([]byte(tc.raw), nil)
		if d.WriteCalls() != tc.want {
			t.Errorf("got %d, want %d for %s", d.WriteCalls(), tc.want, tc.raw)
		}
	}
	var d JcodeDiagnostic
	d.Observe([]byte(one+end), ChildStatus(1))
	if d.WriteCalls() != 0 {
		t.Fatal("failed process reported successful writes")
	}
}
