package adapter

import (
	"strings"
	"testing"
)

func TestPolicyRequiresExplicitModelSelection(t *testing.T) {
	e := Endpoints{ControllerModel: "server/plan:2", WorkerModel: "server/vendor/fast-1.0"}
	p := e.Policy()
	if p.Validate() != nil || p.ControllerModel != e.ControllerModel || p.WorkerModel != e.WorkerModel || p.Classifier != "swarm/task-v1" || p.Version != "native/3" {
		t.Fatal(p)
	}
	for _, bad := range []string{"", "unknown", "group/swarm-worker", "Group/other", "p/", "p//a", "foo/..", "p/x?key", "p/a\n", "p/" + strings.Repeat("a", 127)} {
		q := p
		q.WorkerModel = bad
		if q.Validate() == nil {
			t.Errorf("invalid model accepted: %q", bad)
		}
	}
	for _, change := range []func(*RoutingPolicy){func(q *RoutingPolicy) { q.Version = "native/2" }, func(q *RoutingPolicy) { q.Classifier = "other/model" }, func(q *RoutingPolicy) { q.ControllerGroup = q.WorkerGroup }, func(q *RoutingPolicy) { q.Effort = "low" }, func(q *RoutingPolicy) { q.Stays = "session" }, func(q *RoutingPolicy) { q.Routing = "random" }} {
		q := p
		change(&q)
		if q.Validate() == nil {
			t.Errorf("invalid policy accepted: %+v", q)
		}
	}
	offline := (Endpoints{}).Policy()
	if offline.Validate() != nil || offline.Classifier != "swarm/task-v1" || offline.WorkerModel != "unknown" || offline.ControllerModel != "unknown" {
		t.Fatal(offline)
	}
}
