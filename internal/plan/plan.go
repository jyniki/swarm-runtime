// Package plan defines the task graph independent of the scheduler, Git,
// workbench protocols, model selection and local execution permissions.
package plan

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const IDPattern = `^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`

var safeID = regexp.MustCompile(IDPattern)

type Task struct {
	ID         string   `json:"id"`
	Goal       string   `json:"goal"`
	Depends    []string `json:"depends"`
	Write      []string `json:"write"`
	Node       string   `json:"node"`
	Action     string   `json:"action"`
	Acceptance string   `json:"acceptance"`
	Candidate  string   `json:"candidate,omitempty"`
}

func ValidPath(p string) bool {
	return p != "" && p != "." && !strings.HasPrefix(p, "-") && !strings.HasPrefix(p, "../") && p != ".." && !filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsAny(p, "\x00\n\r\\") && !strings.Contains("/"+strings.ToLower(p)+"/", "/.git/")
}
func Validate(ts []Task, maxTasks int) error {
	if len(ts) == 0 {
		return errors.New("empty plan: at least one task is required")
	}
	if len(ts) > maxTasks {
		return fmt.Errorf("%d tasks exceed max_tasks=%d", len(ts), maxTasks)
	}
	ids := map[string]Task{}
	groups := map[string]string{}
	for _, t := range ts {
		if !safeID.MatchString(t.ID) || t.Goal == "" || ids[t.ID].ID != "" || len(t.Goal) > 24000 || t.Candidate != "" && !safeID.MatchString(t.Candidate) {
			return fmt.Errorf("invalid or duplicate task %q", t.ID)
		}
		if t.Candidate != "" {
			if first, ok := groups[t.Candidate]; !ok {
				groups[t.Candidate] = t.ID
			} else if !slices.Equal(ids[first].Depends, t.Depends) || ids[first].Acceptance != t.Acceptance {
				return fmt.Errorf("candidate group %q requires identical ordered dependencies and acceptance criteria", t.Candidate)
			}
		}
		ids[t.ID] = t
		for _, p := range t.Write {
			if !ValidPath(p) {
				return fmt.Errorf("unsafe scope %q", p)
			}
		}
	}
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) error
	visit = func(k string) error {
		if done[k] {
			return nil
		}
		if visiting[k] || ids[k].ID == "" {
			return fmt.Errorf("unknown dependency or cycle at %q", k)
		}
		visiting[k] = true
		for _, d := range ids[k].Depends {
			if ids[d].Candidate != "" {
				return errors.New("candidates must be leaves")
			}
			if e := visit(d); e != nil {
				return e
			}
		}
		done[k] = true
		return nil
	}
	for k := range ids {
		if e := visit(k); e != nil {
			return e
		}
	}
	return nil
}

// ValidateSelection requires exactly one member of each candidate group.
// A rejected decision is not a selection, even if it includes a valid map.
func ValidateSelection(tasks []Task, choices map[string]string, accepted bool) error {
	if !accepted {
		return errors.New("candidate selection declined")
	}
	groups := make(map[string]bool)
	for _, t := range tasks {
		if t.Candidate != "" {
			groups[t.Candidate] = groups[t.Candidate] || choices[t.Candidate] == t.ID
		}
	}
	if len(groups) != len(choices) {
		return errors.New("expected one selection per candidate group")
	}
	for group, found := range groups {
		if !found {
			return fmt.Errorf("invalid selection for group %q", group)
		}
	}
	return nil
}

func Within(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}
func Overlap(a, b []string) bool {
	for _, v := range a {
		if Within(v, b) {
			return true
		}
	}
	for _, v := range b {
		if Within(v, a) {
			return true
		}
	}
	return false
}
