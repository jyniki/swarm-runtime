package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func observeWorkerProtocol(t *testing.T, protocol, body string) (Route, string) {
	t.Helper()
	row := Route{Kind: "worker", Protocol: protocol, Status: 200, Routed: testWorkerModel, Failure: "response_truncated"}
	row.Mapped, row.Sent = "high", "high"
	res := &http.Response{Header: http.Header{}, Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(body)))}
	if strings.HasPrefix(body, "event:") || strings.HasPrefix(body, "data:") {
		res.Header.Set("Content-Type", "text/event-stream")
	}
	w := httptest.NewRecorder()
	relayResponse(w, res, &row, testWorkerModel, func() {})
	return row, w.Body.String()
}

func TestResponsesWorkerEvidence(t *testing.T) {
	const response = `{"id":"resp","model":"deepseek-flash","status":"completed","reasoning":{"effort":"low"},"usage":{"total_tokens":17,"output_tokens_details":{"reasoning_tokens":4}},"output":[{"type":"function_call","call_id":"call_1","name":"search","arguments":"{}"}]}`
	for _, body := range []string{response, `data: {"type":"response.completed","response":` + response + "}\n\n", strings.Replace(response, `"type":"function_call"`, `"type":"message","content":[{"type":"output_text","text":"OK"}]`, 1)} {
		row, sent := observeWorkerProtocol(t, "responses", body)
		if sent != body || row.Failure != "" || row.Source != "conflict" || row.Reported != "low" || row.Effective != "unknown" || row.ReasoningTokens == nil || *row.ReasoningTokens != 4 || row.Tokens != 17 {
			t.Fatalf("incorrect response %+v", row)
		}
	}
	row, _ := observeWorkerProtocol(t, "responses", strings.Replace(response, `"name":"search"`, `"name":""`, 1))
	if row.Failure != "response_empty" {
		t.Errorf("empty function accepted: %+v", row)
	}
}

func TestMessagesResponse(t *testing.T) {
	const body = `{"id":"msg","model":"deepseek-flash","type":"message","role":"assistant","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"cache_read_input_tokens":5,"output_tokens":7}}`
	for _, tc := range []struct{ from, to, failure string }{
		{"", "", ""}, {"deepseek-flash", "wrong", "unexpected upstream model"}, {"end_turn", "max_tokens", "response_incomplete"}, {"end_turn", "tool_use", "response_empty"}, {"OK", " ", "response_empty"}, {"assistant", "user", "response_invalid"}, {`"input_tokens":3`, `"input_tokens":-1`, "response_invalid"},
	} {
		data := strings.Replace(body, tc.from, tc.to, 1)
		row, sent := observeWorkerProtocol(t, "messages", data)
		if row.Failure != tc.failure || row.Effective != "unknown" || row.Reported != "unknown" || tc.failure == "" && (row.Tokens != 15 || sent != data) || tc.failure != "" && sent != "" {
			t.Errorf("%s: %+v", tc.to, row)
		}
	}
}

func TestMessagesStream(t *testing.T) {
	frame := func(s string) string { return "data: " + s + "\n\n" }
	start := "event: message_start\n" + frame(`{"type":"message_start","message":{"id":"msg","model":"deepseek-flash","type":"message","role":"assistant","content":[],"usage":{"input_tokens":3,"cache_creation_input_tokens":2,"cache_read_input_tokens":5,"output_tokens":0}}}`)
	text := frame(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) + frame(`{"type":"ping"}`) + frame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`)
	tool := frame(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call","name":"read","input":{}}}`) + frame(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{"}}`) + frame(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"}"}}`)
	end := frame(`{"type":"content_block_stop","index":0}`)
	delta := frame(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":4,"cache_creation_input_tokens":2,"cache_read_input_tokens":5,"output_tokens":6}}`)
	call := frame(`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`)
	stop := frame(`{"type":"message_stop"}`)
	failure := frame(`{"type":"error","error":{"type":"rate_limit_error","message":"PRIVATE"}}`)
	valid := start + text + end + delta + stop
	for _, tc := range []struct{ name, body, failure string }{
		{"text", valid, ""}, {"tool", start + tool + end + call + stop, ""},
		{"cut", start + text + end + delta, "response_truncated"}, {"error", start + failure, "limit_unspecified"}, {"late error", valid + failure, "limit_unspecified"},
		{"unclosed", start + text + delta + stop, "response_invalid"}, {"no start", text + end + delta + stop, "response_invalid"}, {"no delta", start + text + end + stop, "response_invalid"}, {"duplicate start", start + valid, "response_invalid"},
		{"empty", start + delta + stop, "response_empty"}, {"missing call", start + text + end + call + stop, "response_empty"}, {"wrong model", strings.Replace(valid, "deepseek-flash", "other", 1), "unexpected upstream model"}, {"limit", strings.Replace(valid, "end_turn", "max_tokens", 1), "response_incomplete"},
		{"bad tool", start + strings.Replace(tool, `"partial_json":"}"`, `"partial_json":"?"`, 1) + end + call + stop, "response_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, sent := observeWorkerProtocol(t, "messages", tc.body)
			if row.Failure != tc.failure || row.Effective != "unknown" || row.Reported != "unknown" || row.ReasoningTokens != nil || strings.Contains(sent, "PRIVATE") || tc.failure == "" && (sent != tc.body || row.Tokens != 17 || row.Response != "msg" || row.Served != "deepseek-flash") {
				t.Fatalf("receipt %+v forwarded %s", row, sent)
			}
		})
	}
}

func TestMessagesThinkingUsage(t *testing.T) {
	const data = `{"id":"msg","model":"deepseek-flash","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":7,"output_tokens_details":{"thinking_tokens":4}}}`
	row, _ := observeWorkerProtocol(t, "messages", data)
	if row.Source != "observed" || row.Effective != "unknown" || row.ReasoningTokens == nil || *row.ReasoningTokens != 4 || row.Tokens != 17 {
		t.Fatalf("lost native usage: %+v", row)
	}
	row, _ = observeWorkerProtocol(t, "messages", strings.Replace(data, `"thinking_tokens":4`, `"thinking_tokens":8`, 1))
	if row.Issue != "invalid_usage" || row.Source != "sent" || row.ReasoningTokens != nil {
		t.Fatalf("invalid usage accepted: %+v", row)
	}
}
