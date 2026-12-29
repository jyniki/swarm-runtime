package routing

import (
	"strings"
	"unicode"
)

type Work struct {
	Goal, Acceptance               string
	Writes, Dependencies, Revision int
	Candidate, Checks              bool
}

type Assessment struct{ Target, Reason string }

func textUnits(text string) int {
	units, letters := 0, 0
	for _, r := range text {
		switch {
		case unicode.IsSpace(r):
			continue
		case unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana):
			units++
		default:
			letters++
		}
	}
	return units + (letters+3)/4
}

func Assess(w Work) Assessment {
	size := textUnits(w.Goal) + textUnits(w.Acceptance)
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
		return "max"
	}
	return ""
}

func ValidAssessment(target, reason string) bool {
	return target != "" && targetFor(reason) == target
}
