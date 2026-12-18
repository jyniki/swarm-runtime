package plan

import "testing"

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
