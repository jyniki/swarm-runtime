package engine

import (
	"context"
	"testing"
)

func TestDispatchBoundaries(t *testing.T) {
	calls := ""
	worker := func(name string) workerExecutor {
		return func(_ context.Context, _ Config, _ *Run, _ Task, _ *Attempt, _ []string) (Result, error) {
			calls += name
			return Result{}, nil
		}
	}
	coordinator := func(name string) controllerExecutor {
		return func(context.Context, Config, *Run, *Attempt) (Result, error) { calls += name; return Result{}, nil }
	}
	exec := executors{local: worker("L"), remote: worker("R"), controller: coordinator("C"), integrate: coordinator("I")}
	for _, tc := range []struct{ kind, node, want string }{
		{"worker", "local", "L"},
		{"worker", "peer", "R"},
		{"review", "local", "C"},
		{"plan", "local", "C"},
		{"selection", "local", "C"},
		{"integration", "local", "I"},
		{"integration", "peer", ""},
		{"review", "peer", ""},
		{"invalid", "local", ""},
		{"worker", "unregistered", ""},
	} {
		calls = ""
		_, err := exec.execute(t.Context(), Config{Nodes: map[string]Node{"peer": {}}}, &Run{Request: Request{Commander: "codex"}}, Task{}, &Attempt{Kind: tc.kind, Node: tc.node}, nil)
		if calls != tc.want || (err != nil) != (tc.want == "") {
			t.Fatalf("%+v: calls=%s err=%v", tc, calls, err)
		}
	}
}
