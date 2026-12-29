package modelkit

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
)

type messageUsage struct {
	Input         *int `json:"input_tokens"`
	CacheRead     *int `json:"cache_read_input_tokens"`
	CacheCreation *int `json:"cache_creation_input_tokens"`
	Output        *int `json:"output_tokens"`
	Details       struct {
		Thinking json.RawMessage `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

type messageBlock struct {
	Type, Text, ID, Name string
	Input                json.RawMessage
	Partial              string `json:"partial_json"`
	Stop                 string `json:"stop_reason"`
}

type messageBody struct {
	ID, Model, Type, Role string
	Content               []messageBlock
	Stop                  string `json:"stop_reason"`
	Usage                 messageUsage
}

type messageEvent struct {
	messageBody
	Message *messageBody
	Index   *int
	Block   messageBlock `json:"content_block"`
	Delta   messageBlock
	Error   *struct{ Code, Type string }
}

type MessageObserver struct {
	ID, Model, ErrorCode, ErrorType string
	Tokens                          int
	Observation                     Observation
	usage                           messageUsage
	index                           int
	block                           messageBlock
	input                           []byte
	text, tool, done                bool
	stop                            string
}

func (m *MessageObserver) Observe(data []byte, name string, stream bool) string {
	var e messageEvent
	if json.Unmarshal(data, &e) != nil || name != "" && name != e.Type {
		return "response_invalid"
	}
	if e.Error != nil {
		m.ErrorCode, m.ErrorType = e.Error.Code, e.Error.Type
		return "response_failed"
	}
	if e.Type == "error" {
		return "response_failed"
	}
	if m.done {
		return "response_invalid"
	}
	if !stream {
		if !m.start(e.messageBody) {
			return "response_invalid"
		}
		for _, block := range e.Content {
			m.block = block
			if !m.endBlock() {
				return "response_invalid"
			}
		}
		m.stop = e.Stop
		return m.finish()
	}
	if e.Type == "ping" {
		return "response_truncated"
	}
	if m.ID == "" {
		if e.Type != "message_start" || e.Message == nil || e.Message.Stop != "" || len(e.Message.Content) != 0 || !m.start(*e.Message) {
			return "response_invalid"
		}
		return "response_truncated"
	}
	if m.stop != "" {
		if e.Type != "message_stop" {
			return "response_invalid"
		}
		return m.finish()
	}
	if e.Type == "message_delta" {
		if m.block.Type != "" || e.Delta.Stop == "" || !m.recordUsage(e.Usage) {
			return "response_invalid"
		}
		m.stop = e.Delta.Stop
		return "response_truncated"
	}
	if e.Index == nil || *e.Index != m.index {
		return "response_invalid"
	}
	switch e.Type {
	case "content_block_start":
		if m.block.Type != "" || e.Block.Type == "" {
			return "response_invalid"
		}
		m.block = e.Block
	case "content_block_delta":
		if !m.appendDelta(e.Delta) {
			return "response_invalid"
		}
	case "content_block_stop":
		if !m.endBlock() {
			return "response_invalid"
		}
	default:
		return "response_invalid"
	}
	return "response_truncated"
}

func (m *MessageObserver) start(body messageBody) bool {
	if body.Type != "message" || body.Role != "assistant" || strings.TrimSpace(body.ID) == "" || body.Model == "" {
		return false
	}
	m.ID, m.Model = body.ID, body.Model
	return m.recordUsage(body.Usage)
}

func (m *MessageObserver) recordUsage(u messageUsage) bool {
	if u.Input == nil {
		u.Input = m.usage.Input
	}
	if u.CacheRead == nil {
		u.CacheRead = m.usage.CacheRead
	}
	if u.CacheCreation == nil {
		u.CacheCreation = m.usage.CacheCreation
	}
	if u.Input == nil || u.Output == nil {
		return false
	}
	total := 0
	for _, n := range []*int{u.Input, u.CacheRead, u.CacheCreation, u.Output} {
		if n == nil {
			continue
		}
		if *n < 0 || *n > math.MaxInt-total {
			return false
		}
		total += *n
	}
	m.usage, m.Tokens = u, total
	return true
}

func (m *MessageObserver) appendDelta(delta messageBlock) bool {
	switch m.block.Type {
	case "text":
		if delta.Type == "citations_delta" {
			return true
		}
		m.text = m.text || strings.TrimSpace(delta.Text) != ""
		return delta.Type == "text_delta"
	case "tool_use", "server_tool_use":
		if delta.Type != "input_json_delta" || len(m.input)+len(delta.Partial) > 16<<20 {
			return false
		}
		m.input = append(m.input, delta.Partial...)
		return true
	case "thinking":
		return delta.Type == "thinking_delta" || delta.Type == "signature_delta"
	}
	return false
}

func (m *MessageObserver) endBlock() bool {
	b := m.block
	switch b.Type {
	case "text":
		m.text = m.text || strings.TrimSpace(b.Text) != ""
	case "tool_use", "server_tool_use":
		input := b.Input
		if len(m.input) > 0 {
			input = m.input
		}
		if strings.TrimSpace(b.ID) == "" || strings.TrimSpace(b.Name) == "" || !bytes.HasPrefix(bytes.TrimSpace(input), []byte("{")) || !json.Valid(input) {
			return false
		}
		m.tool = m.tool || b.Type == "tool_use"
	case "thinking", "web_search_tool_result", "web_fetch_tool_result", "tool_search_tool_result":
	default:
		return false
	}
	m.index++
	m.input = nil
	m.block = messageBlock{}
	return true
}

func (m *MessageObserver) finish() string {
	m.done = true
	switch m.stop {
	case "end_turn", "stop_sequence":
		if !m.text {
			return "response_empty"
		}
	case "tool_use":
		if !m.tool {
			return "response_empty"
		}
	case "max_tokens", "refusal":
		return "response_incomplete"
	default:
		return "response_invalid"
	}
	var thinking int
	raw := m.usage.Details.Thinking
	if json.Unmarshal(raw, &thinking) == nil && string(raw) != "null" && thinking >= 0 && thinking <= *m.usage.Output {
		m.Observation.tokens = &thinking
	} else if len(raw) > 0 && string(raw) != "null" {
		m.Observation.invalidUsage = true
	}
	return ""
}
