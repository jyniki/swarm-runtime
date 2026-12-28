package plan

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskLimitIncludesReadOnlyTasks(t *testing.T) {
	tasks := []Task{{ID: "write", Goal: "write", Write: []string{"out"}}, {ID: "read", Goal: "inspect"}}
	if err := Validate(tasks, 2); err != nil {
		t.Fatal(err)
	}
	if err := Validate(nil, 2); err == nil || !strings.Contains(err.Error(), "empty plan") {
		t.Fatalf("expected an empty plan diagnostic, got %v", err)
	}
	if err := Validate(tasks, 1); err == nil || !strings.Contains(err.Error(), "2 tasks exceed max_tasks=1") {
		t.Fatalf("expected the rejected count and limit, got %v", err)
	}
}

func TestCandidateDecision(t *testing.T) {
	tasks := []Task{
		{ID: "a", Goal: "first", Candidate: "parser"},
		{ID: "b", Goal: "second", Candidate: "parser"},
		{ID: "c", Goal: "third", Candidate: "writer"},
	}
	if err := Validate(tasks, 3); err != nil {
		t.Fatal(err)
	}
	valid := map[string]string{"parser": "b", "writer": "c"}
	if err := ValidateSelection(tasks, valid, true); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSelection(tasks, valid, false); err == nil {
		t.Fatal("declined choice accepted")
	}
	for _, invalid := range []map[string]string{
		{"parser": "b"},
		{"parser": "b", "writer": "a"},
		{"parser": "b", "writer": "c", "extra": "a"},
	} {
		if err := ValidateSelection(tasks, invalid, true); err == nil {
			t.Fatal("accepted invalid group membership", invalid)
		}
	}
	tasks[2].Depends = []string{"a"}
	if err := Validate(tasks, 3); err == nil {
		t.Fatal("dependent could consume an unselected candidate")
	}
}

func TestCandidateGroupComparison(t *testing.T) {
	base := []Task{
		{ID: "seed", Goal: "prepare common input"},
		{ID: "rules", Goal: "prepare common rules"},
		{ID: "table", Goal: "table parser", Candidate: "parser", Depends: []string{"seed", "rules"}, Acceptance: "parse fixture"},
		{ID: "stream", Goal: "stream parser", Candidate: "parser", Depends: []string{"seed", "rules"}, Acceptance: "parse fixture"},
		{ID: "writer", Goal: "other choice", Candidate: "output", Acceptance: "write fixture"},
	}
	if err := Validate(base, len(base)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		depends    []string
		acceptance string
	}{
		{"different input", []string{"seed"}, "parse fixture"},
		{"different replay order", []string{"rules", "seed"}, "parse fixture"},
		{"different criterion", []string{"seed", "rules"}, "only parse empty files"},
		{"missing criterion", []string{"seed", "rules"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tasks := append([]Task(nil), base...)
			tasks[3].Depends, tasks[3].Acceptance = tc.depends, tc.acceptance
			if err := Validate(tasks, len(tasks)); err == nil || !strings.Contains(err.Error(), "parser") {
				t.Fatalf("expected a comparison error identifying the parser group, got %v", err)
			}
		})
	}
}

func FuzzWriteScope(f *testing.F) {
	for _, seed := range []string{"src/main.go", "../outside", "a/.Git/config", "lib/../src", "目录/文件", "-option", "src//main"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, p string) {
		if !ValidPath(p) {
			return
		}
		if !filepath.IsLocal(p) || strings.ContainsAny(p, "\x00\r\n\\") {
			t.Fatal("invalid checkout path")
		}
		for _, part := range strings.Split(p, "/") {
			if part == "." || part == ".." || part == "" || strings.EqualFold(part, ".git") {
				t.Fatal("invalid path component")
			}
		}
		scope := []string{p}
		if !Within(p+"/child", scope) || Within(p+"-other/child", scope) || Overlap(scope, []string{p + "-other"}) {
			t.Fatal("write scope crossed a component boundary")
		}
	})
}
