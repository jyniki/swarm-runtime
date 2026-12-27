package engine

import (
	"strings"
	"testing"
)

func TestCommanderSnapshotOmitsExecutionPayloads(t *testing.T) {
	run := &Run{ID: "run", Attempts: []*Attempt{{
		ID: "attempt", Task: "task", Kind: "worker", Status: "done",
		Outputs: map[string]string{"suite": strings.Repeat("o", 1000)},
		Checks:  map[string]string{"suite": strings.Repeat("c", 1000)},
		Result: Result{
			Patch:  strings.Repeat("p", 100000),
			Plan:   []Task{{ID: "old", Goal: "old"}},
			Routes: []Route{{Model: strings.Repeat("r", 1000)}},
			SharedTrace: &SharedTrace{
				Archive: strings.Repeat("a", 100000),
			},
			Checkpoint: strings.Repeat("k", 1000),
			Path:       "/private/delivery",
			Engine:     "private-engine",
			Session:    "private-session",
			Text:       "repair evidence",
			Hash:       strings.Repeat("h", 64),
		},
	}}}

	snapshot := commanderSnapshot(run)
	if snapshot == run || snapshot.Attempts[0] == run.Attempts[0] {
		t.Fatal("snapshot aliases the run")
	}
	result := snapshot.Attempts[0].Result
	if result.Patch != "" || result.Plan != nil || result.Routes != nil || result.SharedTrace != nil || result.Checkpoint != "" || result.Path != "" || result.Engine != "" || result.Session != "" {
		t.Fatal("execution payload leaked into commander snapshot")
	}
	if result.Text != "repair evidence" || result.Hash == "" || snapshot.Attempts[0].Task != "task" {
		t.Fatal("controller evidence was dropped")
	}
	if snapshot.Attempts[0].Outputs != nil || snapshot.Attempts[0].Checks != nil {
		t.Fatal("check payload leaked into commander snapshot")
	}
	if len(jsonBytes(snapshot)) >= len(jsonBytes(run))/2 {
		t.Fatal("snapshot did not materially reduce historical payload")
	}
}
