package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
)

type gatewayError struct {
	Code, Type string
}

func rejectedFailure(status int, body io.Reader, protocol, expected string) string {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "gateway rejected"
	}
	var rejected struct {
		Error *struct {
			gatewayError
			Param   string
			Message json.RawMessage
		}
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err == nil && len(data) <= limit && json.Unmarshal(data, &rejected) == nil && rejected.Error != nil {
		if failure := rejected.Error.failure(); failure != "response_failed" {
			return failure
		}
		if (status == 400 || status == 422) && rejected.Error.Code == "unsupported_parameter" && rejected.Error.Param != "" && rejected.Error.Param == modelkit.EffortParameter(protocol) {
			return "effort_unsupported"
		}
		if status == http.StatusBadRequest && protocol == "responses" && rejected.Error.Type == "invalid_request_error" && rejected.Error.Code == "" {
			var message string
			model := modelID(expected)
			if json.Unmarshal(rejected.Error.Message, &message) == nil && message == "OpenAI: "+model+" requires Responses for tool calls; this account only supports Chat Completions" {
				return "responses_required"
			}
		}
	}
	if status == http.StatusTooManyRequests {
		return "limit_unspecified"
	}
	return "gateway rejected"
}

func (e gatewayError) failure() string {
	var quota, rate, generic bool
	for _, code := range []string{e.Code, e.Type} {
		switch code {
		case "insufficient_quota", "usage_limit_reached", "quota_exhausted":
			quota = true
		case "rate_limit_exceeded":
			rate = true
		case "rate_limit_error":
			generic = true
		}
	}
	switch {
	case quota && !rate:
		return "quota_exhausted"
	case rate && !quota:
		return "rate_limited"
	case generic || quota && rate:
		return "limit_unspecified"
	}
	return "response_failed"
}

type gatewayMessage struct {
	Content string
	Tools   []struct{ Function struct{ Name string } } `json:"tool_calls"`
}

type gatewayResponse struct {
	ID, Model, Status string
	Error             *gatewayError
	modelkit.Metadata
	Output []struct {
		Type, Name string
		CallID     string `json:"call_id"`
		Content    []struct{ Type, Text string }
	}
	Choices []struct {
		Delta, Message gatewayMessage
		Finish         string `json:"finish_reason"`
	}
}

type gatewayEvent struct {
	gatewayResponse
	Type, Code string
	Response   *gatewayResponse
}

type responseObserver struct {
	*Route
	observation modelkit.Observation
	messages    modelkit.MessageObserver
	text, tool  bool
}

func (r *responseObserver) observeResponse(data []byte, model, name string, stream bool) {
	if r.Failure != "response_truncated" && r.Failure != "" {
		return
	}
	if r.Protocol == "messages" {
		m := &r.messages
		r.Failure = m.Observe(data, name, stream)
		if r.Failure == "response_failed" {
			r.Failure = gatewayError{Code: m.ErrorCode, Type: m.ErrorType}.failure()
		}
		if m.Model != "" && !sameModel(model, m.Model) {
			r.Failure = "unexpected upstream model"
			return
		}
		if m.ID != "" {
			r.Response, r.Served, r.Tokens = m.ID, m.Model, m.Tokens
		}
		r.observation = m.Observation
		return
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		return
	}
	var event gatewayEvent
	if json.Unmarshal(data, &event) != nil {
		r.Failure = "response_invalid"
		return
	}
	if name != "" && name != "message" {
		if event.Type != "" && event.Type != name {
			r.Failure = "response_invalid"
			return
		}
		event.Type = name
	}
	body := &event.gatewayResponse
	if event.Response != nil {
		body = event.Response
	}
	if body.ID != "" {
		if r.Response != "" && body.ID != r.Response {
			r.Failure = "response_invalid"
			return
		}
		r.Response = body.ID
	}
	if body.Model != "" {
		if !sameModel(model, body.Model) {
			r.Failure = "unexpected upstream model"
			return
		}
		r.Served = body.Model
	}
	r.observation.Observe(body.Metadata, r.Protocol == "chat/completions")
	if body.Usage.Tokens > 0 {
		r.Tokens = body.Usage.Tokens
	}
	switch {
	case body.Error != nil:
		r.Failure = body.Error.failure()
	case event.Error != nil:
		r.Failure = event.Error.failure()
	case one(event.Type, "response.failed", "error") || one(body.Status, "failed", "cancelled"):
		r.Failure = gatewayError{Code: event.Code}.failure()
	case event.Type == "response.incomplete" || body.Status == "incomplete":
		r.Failure = "response_incomplete"
	case r.Protocol == "responses":
		if stream && event.Type != "response.completed" {
			return
		}
		if body.Status != "completed" || body.ID == "" {
			r.Failure = "response_invalid"
			return
		}
		r.Failure = "response_empty"
		for _, item := range body.Output {
			if r.Kind == "worker" && item.Type == "function_call" && strings.TrimSpace(item.Name) != "" && strings.TrimSpace(item.CallID) != "" {
				r.Failure = ""
				return
			}
			for _, content := range item.Content {
				if content.Type == "output_text" && strings.TrimSpace(content.Text) != "" {
					r.Failure = ""
					return
				}
			}
		}
	case r.Protocol == "chat/completions":
		for _, choice := range body.Choices {
			message := choice.Message
			if stream {
				message = choice.Delta
			}
			r.text = r.text || strings.TrimSpace(message.Content) != ""
			for _, call := range message.Tools {
				r.tool = r.tool || strings.TrimSpace(call.Function.Name) != ""
			}
			switch choice.Finish {
			case "":
			case "stop", "tool_calls":
				if r.Response == "" {
					r.Failure = "response_invalid"
					return
				}
				if choice.Finish == "stop" && !r.text || choice.Finish == "tool_calls" && !r.tool {
					r.Failure = "response_empty"
					return
				}
				r.Failure = ""
			default:
				r.Failure = "response_incomplete"
				return
			}
		}
	default:
		r.Failure = "response_invalid"
	}
}

func (r *Route) observeEffort(header http.Header, observed modelkit.Observation) {
	var confirmation []string
	if strings.TrimSpace(r.Response) == "" || !r.completedReceipt() {
		observed = modelkit.Observation{}
	} else {
		confirmation = header.Values("Swarm-Effective-Effort")
	}
	r.Evidence, r.Effective = observed.Resolve(r.Mapped, r.Sent, r.Tokens, confirmation)
}

func eventLines() bufio.SplitFunc {
	var afterCR bool
	var scanned int
	return func(data []byte, _ bool) (int, []byte, error) {
		start := 0
		if afterCR && len(data) > 0 && data[0] == '\n' {
			start = 1
		}
		afterCR = false
		offset := start + scanned
		if i := bytes.IndexAny(data[offset:], "\r\n"); i >= 0 {
			end := offset + i
			scanned = 0
			afterCR = data[end] == '\r'
			return end + 1, data[start:end], nil
		}
		scanned = len(data) - start
		return start, nil, nil
	}
}

func relayResponse(w http.ResponseWriter, res *http.Response, row *Route, model string, publish func()) {
	const limit = 16 << 20
	observer := responseObserver{Route: row}
	observe := func(data []byte, name string, stream bool) {
		observer.observeResponse(data, model, name, stream)
		row.observeEffort(res.Header, observer.observation)
	}
	contentType := res.Header.Get("Content-Type")
	media, _, _ := strings.Cut(contentType, ";")
	stream := strings.EqualFold(strings.TrimSpace(media), "text/event-stream")
	if stream {
		contentType = "text/event-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if !stream {
		data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(data) > limit {
			return
		}
		observe(data, "", false)
		publish()
		if row.Failure == "" {
			w.Write(data)
		}
		return
	}
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(nil, limit)
	scanner.Split(eventLines())
	var frame, event []byte
	var name string
	first := true
	for scanner.Scan() {
		field := scanner.Bytes()
		if first {
			field = bytes.TrimPrefix(field, []byte("\ufeff"))
			first = false
		}
		if len(frame)+len(field)+1 > limit {
			return
		}
		frame = append(frame, field...)
		frame = append(frame, '\n')
		if value, ok := bytes.CutPrefix(field, []byte("event:")); ok {
			name = string(bytes.TrimSpace(value))
		}
		if payload, ok := bytes.CutPrefix(field, []byte("data:")); ok {
			event = append(event, payload...)
			event = append(event, '\n')
		}
		if len(field) != 0 {
			continue
		}
		if len(event) > 0 {
			before := *row
			observe(bytes.TrimSpace(event), name, true)
			event = event[:0]
			if before != *row {
				publish()
			}
			if row.Failure != "" && row.Failure != "response_truncated" {
				return
			}
		}
		if _, e := w.Write(frame); e != nil {
			return
		}
		frame = frame[:0]
		name = ""
		w.(http.Flusher).Flush()
	}
}
