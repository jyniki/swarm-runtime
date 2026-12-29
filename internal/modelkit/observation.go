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
	Source          string `json:"evidence_source"`
	Issue           string `json:"effort_issue"`
}

func (e Evidence) source(sent, effective string) string {
	switch {
	case e.Issue == "unsupported":
		return "unsupported"
	case e.Issue == "conflicting_reports" || ValidEffort(e.Reported) && e.Reported != sent || ValidEffort(effective) && effective != sent:
		return "conflict"
	case ValidEffort(effective):
		return "confirmed"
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

func (o Observation) Resolve(mapped, sent string, total int, confirmation []string) (Evidence, string) {
	e := Evidence{Mapped: mapped, Reported: "unknown", Issue: "none"}
	effective := "unknown"
	if o.invalidUsage || total > 0 && o.tokens != nil && *o.tokens > total {
		e.Issue = "invalid_usage"
	} else {
		e.ReasoningTokens = o.tokens
	}
	if len(confirmation) == 1 && ValidEffort(confirmation[0]) {
		effective = confirmation[0]
	} else if len(confirmation) > 0 {
		e.Issue = "invalid_confirmation"
	}
	switch {
	case o.conflictingReports:
		e.Issue = "conflicting_reports"
	case o.invalidReport:
		e.Issue = "invalid_report"
	case o.reported != "":
		e.Reported = o.reported
	}
	e.Source = e.source(sent, effective)
	return e, effective
}

func (e Evidence) Valid(sent, effective string, total int, completed, unsupported bool) bool {
	for _, s := range []string{e.Mapped, sent, effective, e.Reported} {
		if s != "unknown" && !ValidEffort(s) {
			return false
		}
	}
	if total < 0 || sent != "unknown" && sent != e.Mapped || completed && sent == "unknown" || e.ReasoningTokens != nil && (*e.ReasoningTokens < 0 || total > 0 && *e.ReasoningTokens > total) {
		return false
	}
	if !completed && (e.Reported != "unknown" || effective != "unknown" || e.ReasoningTokens != nil || e.Issue != "none" && e.Issue != "unsupported") {
		return false
	}
	if (e.Issue == "unsupported") != unsupported || e.Source != e.source(sent, effective) {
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
	case "invalid_confirmation":
		return effective == "unknown"
	default:
		return false
	}
}
