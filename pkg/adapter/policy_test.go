package adapter

import (
	"strings"
	"testing"
)

func TestPolicyRequiresExplicitModelSelection(t *testing.T) {
	e := Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", ControllerModel: "server/plan:2", WorkerModel: "server/vendor/fast-1.0"}
	p := e.Policy()
	if p.Validate() != nil || p.Controller.Model != e.ControllerModel || p.Worker.Model != e.WorkerModel || p.Classifier != "swarm/task-v2" || p.Version != "native/7" {
		t.Fatal(p)
	}
	for _, bad := range []string{"", "unknown", "unknown/fixture", "p/", "p//a", "foo/..", "p/x?key", "p/a\n", "p/" + strings.Repeat("a", 127)} {
		q := p
		q.Worker.Model = bad
		if q.Validate() == nil {
			t.Errorf("invalid model accepted: %q", bad)
		}
	}
	for _, change := range []func(*RoutingPolicy){func(q *RoutingPolicy) { q.Version = "native/2" }, func(q *RoutingPolicy) { q.Classifier = "other/model" }, func(q *RoutingPolicy) { q.Controller.Agent = q.Worker.Agent }, func(q *RoutingPolicy) { q.Effort = "low" }, func(q *RoutingPolicy) { q.Worker.Provider = "wrong" }, func(q *RoutingPolicy) { q.Controller.Protocol = q.Worker.Protocol }} {
		q := p
		change(&q)
		if q.Validate() == nil {
			t.Errorf("invalid policy accepted: %+v", q)
		}
	}
	offline := (Endpoints{}).Policy()
	if offline.Validate() != nil || offline.Classifier != "swarm/task-v2" || offline.Worker.Model != "unknown" || offline.Controller.Model != "unknown" {
		t.Fatal(offline)
	}
}

func TestProtocolBinding(t *testing.T) {
	e := Endpoints{ControllerProtocol: "responses", ControllerModel: "example/plan", WorkerModel: "deepseek/code"}
	for _, wire := range []string{"responses", "chat/completions", "messages"} {
		e.WorkerProtocol = wire
		if p := e.Policy(); p.Worker.Protocol != wire || p.Validate() != nil {
			t.Fatalf("wrong worker protocol: %+v", p)
		}
	}
	e.WorkerModel = "other/code"
	for _, wire := range []string{"messages", "", "unknown", "auto"} {
		e.WorkerProtocol = wire
		if e.Policy().Validate() == nil {
			t.Fatal(wire)
		}
	}
	if (Endpoints{}).Policy().Worker.Protocol != "unknown" {
		t.Fatal("implicit worker protocol")
	}
}
