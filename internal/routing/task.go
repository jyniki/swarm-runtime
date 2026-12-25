package routing

import (
	"strings"
	"unicode/utf8"
)

type Work struct {
	Goal, Acceptance               string
	Writes, Dependencies, Revision int
	Candidate, Checks              bool
}

type Assessment struct{ Target, Reason string }

func Assess(w Work) Assessment {
	size := utf8.RuneCountInString(strings.TrimSpace(w.Goal)) + utf8.RuneCountInString(strings.TrimSpace(w.Acceptance))
	var reason string
	switch {
	case w.Writes >= 5 || w.Dependencies >= 4 || size >= 4096:
		reason = "wide_scope"
	case w.Revision > 1:
		reason = "revision"
	case w.Candidate:
		reason = "candidate"
	case w.Dependencies > 0:
		reason = "dependencies"
	case w.Writes >= 2:
		reason = "cross_file"
	case size >= 512:
		reason = "complex_goal"
	case w.Writes > 0 || w.Checks || strings.TrimSpace(w.Acceptance) != "":
		reason = "acceptance"
	default:
		reason = "bounded"
	}
	return Assessment{Target: targetFor(reason), Reason: reason}
}

func targetFor(reason string) string {
	switch reason {
	case "bounded":
		return "low"
	case "acceptance":
		return "medium"
	case "dependencies", "cross_file", "complex_goal", "revision", "candidate":
		return "high"
	case "wide_scope":
		return "xhigh"
	}
	return ""
}

func ValidAssessment(target, reason string) bool {
	return target != "" && targetFor(reason) == target
}
