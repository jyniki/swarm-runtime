package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestRoutingEvidence(t *testing.T) {
	key := digest([]byte("synthetic"))
	r := Run{ID: "abc", Revision: 1, Path: "PRIVATE", Request: Request{Goal: "PRIVATE", Checks: []string{"verify"}}, State: "awaiting_review", Attempts: []*Attempt{{Kind: "worker", Task: "PRIVATE", Revision: 1, Status: "failed", Error: "PRIVATE", Result: Result{Text: "PRIVATE", Routes: []Route{{Request: "PRIVATE", Status: 502}}}}, {Kind: "worker", Task: "PRIVATE", Status: "done", Revision: 1, Result: Result{Routes: []Route{{Response: "PRIVATE", PolicyFingerprint: key, Estimate: 0.02, Tokens: 80, Status: 200, Sent: "high"}}}}, {Kind: "integration", Task: "@integration", Revision: 1, Status: "done", Result: Result{Passed: true}}}}
	v := evidenceFor(&r)
	if strings.Contains(string(jsonBytes(v)), "PRIVATE") || len(v.Rows) != 2 || !v.ChecksPassed || v.Rows[0].Cost != nil || v.Rows[0].Policy != "unknown" || v.Rows[1].Task != v.Rows[0].Task || v.Rows[1].Policy != key || v.Rows[1].Target != "unknown" {
		t.Fatal(v)
	}
	r.Request.Checks = nil
	r.Revision++
	if evidenceFor(&r).ChecksPassed {
		t.Fatal("stale checks")
	}
	r.Attempts[0].Status = "running"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/health" {
			reply(w, 200, object{"protocol": Protocol, "instance": auth.Instance("synthetic"), "capabilities": adminCaps, "routing_policy": adapter.CurrentPolicy(), "adapters": defaults().bindings()})
			return
		}
		fmt.Fprint(w, string(jsonBytes(r)))
	}))
	defer srv.Close()
	t.Setenv("SWARM_HOME", t.TempDir())
	must(t, atomicFile(tokenFile(), []byte("synthetic")))
	t.Setenv("SWARM_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	if e := evidenceCLI(context.Background(), []string{"abc"}); e == nil || !strings.Contains(e.Error(), "in-flight") {
		t.Fatal(e)
	}
}

func TestIndividualModelEvidenceRequired(t *testing.T) {
	row := Route{Model: routing.WorkerGroup, Status: 200, Requested: "low", Target: "medium", Sent: "high", Routed: routing.WorkerModel, Served: "deepseek-flash"}
	must(t, verifyRoutes([]Route{row}, routing.WorkerModel))
	for _, model := range []string{"", "unknown", routing.WorkerGroup, "foreign/deepseek-flash", "other"} {
		unsupported := row
		unsupported.Served = model
		if verifyRoutes([]Route{row, unsupported}, routing.WorkerModel) == nil {
			t.Errorf("accepted missing or foreign served model %q", model)
		}
	}
}
