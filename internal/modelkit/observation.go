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
	reported                                        string
	tokens                                          *int
	invalidReport, conflictingReports, invalidUsage bool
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
			o.invalidReport = true
		}
		effort, tokens = info.Effort, m.Usage.Output.Reasoning
	}
	if len(effort) > 0 && string(effort) != "null" {
		var s string
		if json.Unmarshal(effort, &s) != nil || !ValidEffort(s) {
			o.invalidReport = true
		} else if o.reported != "" && o.reported != s {
			o.conflictingReports = true
		} else {
			o.reported = s
		}
	}
	if len(tokens) > 0 && string(tokens) != "null" {
		var n int
		if json.Unmarshal(tokens, &n) != nil || n < 0 || o.tokens != nil && *o.tokens != n {
			o.invalidUsage = true
		} else if o.tokens == nil {
			o.tokens = &n
		}
	}
}

type Evidence struct {
	Mapped          string `json:"mapped_effort"`
	Reported        string `json:"reported_effort"`
	ReasoningTokens *int   `json:"reasoning_tokens"`
	Verification    string `json:"verification"`
	Issue           string `json:"effort_issue"`
}

func (e Evidence) verification(sent string) string {
	switch {
	case e.Issue == "unsupported":
		return "unsupported"
	case e.Issue == "conflicting_reports" || ValidEffort(e.Reported) && e.Reported != sent:
		return "conflict"
	case ValidEffort(e.Reported):
		return "reported"
	case e.ReasoningTokens != nil && *e.ReasoningTokens > 0:
		return "observed"
	case ValidEffort(sent):
		return "sent"
	default:
		return "unknown"
	}
}

func (o Observation) Resolve(mapped, sent string, total int) Evidence {
	e := Evidence{Mapped: mapped, Reported: "unknown", Issue: "none"}
	if o.invalidUsage || total > 0 && o.tokens != nil && *o.tokens > total {
		e.Issue = "invalid_usage"
	} else {
		e.ReasoningTokens = o.tokens
	}
	switch {
	case o.conflictingReports:
		e.Issue = "conflicting_reports"
	case o.invalidReport:
		e.Issue = "invalid_report"
	case o.reported != "":
		e.Reported = o.reported
	}
	e.Verification = e.verification(sent)
	return e
}

func (e Evidence) Valid(sent string, total int, completed, unsupported bool) bool {
	for _, s := range []string{e.Mapped, sent, e.Reported} {
		if s != "unknown" && !ValidEffort(s) {
			return false
		}
	}
	if total < 0 || sent != "unknown" && sent != e.Mapped || completed && sent == "unknown" || e.ReasoningTokens != nil && (*e.ReasoningTokens < 0 || total > 0 && *e.ReasoningTokens > total) {
		return false
	}
	if !completed && (e.Reported != "unknown" || e.ReasoningTokens != nil || e.Issue != "none" && e.Issue != "unsupported") {
		return false
	}
	if (e.Issue == "unsupported") != unsupported || e.Verification != e.verification(sent) {
		return false
	}
	switch e.Issue {
	case "none":
		return true
	case "unsupported":
		return !completed && ValidEffort(sent)
	case "invalid_report", "conflicting_reports":
		return e.Reported == "unknown"
	case "invalid_usage":
		return e.ReasoningTokens == nil
	default:
		return false
	}
}
