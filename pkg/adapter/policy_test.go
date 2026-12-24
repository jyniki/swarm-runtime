package adapter

import (
	"strings"
	"testing"
)

func TestPolicyRequiresExplicitModelSelection(t *testing.T) {
	e := Endpoints{ControllerModel: "server/plan:2", WorkerModel: "server/vendor/fast-1.0", ClassifierModel: "internal/rank_1"}
	p := e.Policy()
	if p.Validate() != nil || p.ControllerModel != e.ControllerModel || p.WorkerModel != e.WorkerModel || p.Classifier != e.ClassifierModel || p.Version != "native/2" {
		t.Fatal(p)
	}
	for _, bad := range []string{"", "unknown", "group/swarm-worker", "Group/other", "p/", "p//a", "foo/..", "p/x?key", "p/a\n", "p/" + strings.Repeat("a", 127)} {
		q := p
		q.WorkerModel = bad
		if q.Validate() == nil {
			t.Errorf("invalid model accepted: %q", bad)
		}
	}
	for _, change := range []func(*RoutingPolicy){func(q *RoutingPolicy) { q.Version = "" }, func(q *RoutingPolicy) { q.ControllerGroup = q.WorkerGroup }, func(q *RoutingPolicy) { q.Effort = "low" }, func(q *RoutingPolicy) { q.Stays = "session" }, func(q *RoutingPolicy) { q.Routing = "random" }} {
		q := p
		change(&q)
		if q.Validate() == nil {
			t.Errorf("invalid policy accepted: %+v", q)
		}
	}
	offline := (Endpoints{}).Policy()
	if offline.Validate() != nil || offline.Classifier != "unknown" || offline.WorkerModel != "unknown" || offline.ControllerModel != "unknown" {
		t.Fatal(offline)
	}
}
