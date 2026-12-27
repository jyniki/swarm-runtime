package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/routing"
)

type gatewayError struct {
	Code, Type string
}

func rejectedFailure(status int, body io.Reader, group, expected string) string {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "gateway rejected"
	}
	var rejected struct {
		Error *struct {
			gatewayError
			Message json.RawMessage
		}
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err == nil && len(data) <= limit && json.Unmarshal(data, &rejected) == nil && rejected.Error != nil {
		if failure := rejected.Error.failure(); failure != "response_failed" {
			return failure
		}
		if status == http.StatusBadRequest && group == routing.ControllerGroup && rejected.Error.Type == "invalid_request_error" && rejected.Error.Code == "" {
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
	Usage             struct {
		Tokens int `json:"total_tokens"`
	}
	Output  []struct{ Content []struct{ Type, Text string } }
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
	text, tool bool
}

func (r *responseObserver) observeResponse(data []byte, model, name string, stream bool) {
	if r.Failure != "response_truncated" && r.Failure != "" {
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
	if body.Model != "" && body.Model != r.Model {
		if !sameModel(model, body.Model) {
			r.Failure = "unexpected upstream model"
			return
		}
		r.Served = body.Model
	}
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
	case r.Kind == "controller":
		if stream && event.Type != "response.completed" {
			return
		}
		if body.Status != "completed" || body.ID == "" {
			r.Failure = "response_invalid"
			return
		}
		r.Failure = "response_empty"
		for _, item := range body.Output {
			for _, content := range item.Content {
				if content.Type == "output_text" && strings.TrimSpace(content.Text) != "" {
					r.Failure = ""
					return
				}
			}
		}
	default:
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
	}
}

func (r *Route) observeEffort(header http.Header) {
	r.Effective = "unknown"
	if strings.TrimSpace(r.Response) == "" {
		return
	}
	if values := header.Values("Swarm-Effective-Effort"); len(values) == 1 {
		r.Effective = values[0]
		if !r.validEffectiveEffort() {
			r.Effective = "unknown"
		}
	}
}

func relayResponse(w http.ResponseWriter, res *http.Response, row *Route, model string, publish func()) {
	const limit = 16 << 20
	observer := responseObserver{Route: row}
	observe := func(data []byte, name string, stream bool) {
		observer.observeResponse(data, model, name, stream)
		row.observeEffort(res.Header)
	}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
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
	var frame, event []byte
	var name string
	for scanner.Scan() {
		field := scanner.Bytes()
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
