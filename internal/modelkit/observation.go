package modelkit

import "encoding/json"

type TokenDetails struct {
	Reasoning json.RawMessage `json:"reasoning_tokens"`
}

type Metadata struct {
	Reasoning  json.RawMessage `json:"reasoning"`
	ChatEffort json.RawMessage `json:"reasoning_effort"`
	Usage      struct {
		Tokens     int          `json:"total_tokens"`
		Output     TokenDetails `json:"output_tokens_details"`
		Completion TokenDetails `json:"completion_tokens_details"`
	} `json:"usage"`
}

type Observation struct {
	reported                              string
	tokens                                *int
	inconsistentEffort, inconsistentUsage bool
}

func ValidEffort(s string) bool {
	switch s {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return true
	}
	return false
}

func (o *Observation) Observe(m Metadata, chat bool) {
	effort, tokens := m.ChatEffort, m.Usage.Completion.Reasoning
	if !chat {
		var info struct {
			Effort json.RawMessage `json:"effort"`
		}
		if len(m.Reasoning) > 0 && json.Unmarshal(m.Reasoning, &info) != nil {
			o.inconsistentEffort = true
		}
		effort, tokens = info.Effort, m.Usage.Output.Reasoning
	}
	if len(effort) > 0 && string(effort) != "null" {
		var s string
		if json.Unmarshal(effort, &s) != nil || !ValidEffort(s) || o.reported != "" && o.reported != s {
			o.inconsistentEffort = true
		} else {
			o.reported = s
		}
	}
	if len(tokens) > 0 && string(tokens) != "null" {
		var n int
		if json.Unmarshal(tokens, &n) != nil || n < 0 || o.tokens != nil && *o.tokens != n {
			o.inconsistentUsage = true
		} else if o.tokens == nil {
			o.tokens = &n
		}
	}
}

func (o Observation) Values(total int) (string, *int) {
	if o.inconsistentEffort || o.reported == "" {
		o.reported = "unknown"
	}
	if o.inconsistentUsage || total > 0 && o.tokens != nil && *o.tokens > total {
		o.tokens = nil
	}
	return o.reported, o.tokens
}

type Evidence struct {
	Mapped          string `json:"mapped_effort"`
	Reported        string `json:"reported_effort"`
	ReasoningTokens *int   `json:"reasoning_tokens"`
	Source          string `json:"evidence_source"`
}

func (o Observation) Evidence(mapped, effective string, total int) Evidence {
	reported, tokens := o.Values(total)
	e := Evidence{Mapped: mapped, Reported: reported, ReasoningTokens: tokens, Source: "unknown"}
	switch {
	case ValidEffort(effective):
		e.Source = "confirmed"
	case ValidEffort(reported):
		e.Source = "reported"
	case tokens != nil:
		e.Source = "usage"
	case ValidEffort(mapped):
		e.Source = "mapped"
	}
	return e
}

func (e Evidence) Valid(mapped, effective string, total int, completed bool) bool {
	if mapped != "unknown" && !ValidEffort(mapped) || effective != "unknown" && !ValidEffort(effective) || e.Reported != "unknown" && !ValidEffort(e.Reported) || e.ReasoningTokens != nil && *e.ReasoningTokens < 0 {
		return false
	}
	var o Observation
	if completed {
		o.reported = e.Reported
		o.tokens = e.ReasoningTokens
	} else if effective != "unknown" {
		return false
	}
	return e == o.Evidence(mapped, effective, total)
}
