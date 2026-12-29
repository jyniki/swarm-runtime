package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
)

func TestRoutingEvidence(t *testing.T) {
	key := digest([]byte("synthetic"))
	r := Run{ID: "abc", Revision: 1, Path: "PRIVATE", Request: Request{Goal: "PRIVATE", Checks: []string{"verify"}}, State: "awaiting_review", Attempts: []*Attempt{{Kind: "worker", Task: "PRIVATE", Revision: 1, Status: "failed", Error: "PRIVATE", Result: Result{Text: "PRIVATE", Routes: []Route{{Request: "PRIVATE", Effective: "unknown", Status: 502}}}}, {Kind: "worker", Task: "PRIVATE", Status: "done", Revision: 1, Result: Result{Routes: []Route{{Response: "PRIVATE", Effective: "unknown", PolicyFingerprint: key, Estimate: 0.02, Tokens: 80, Status: 200, Sent: "high"}}}}, {Kind: "integration", Task: "@integration", Revision: 1, Status: "done", Result: Result{Passed: true}}}}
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
			reply(w, 200, testAdminHealth("synthetic"))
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
	r.Attempts[0].Status = "failed"
	for _, value := range []string{"", "auto", "low"} {
		r.Attempts[0].Result.Routes[0].Effective = value
		if e := evidenceCLI(context.Background(), []string{"abc"}); e == nil || !strings.Contains(e.Error(), "invalid effective effort") {
			t.Fatalf("export accepted inconsistent effort %q: %v", value, e)
		}
	}
}

func TestIndividualModelEvidenceRequired(t *testing.T) {
	row := Route{Kind: "worker", Turn: 1, PolicyFingerprint: digest([]byte("policy")), Model: testWorkerModel, Agent: "jcode", Provider: "deepseek", Protocol: "chat/completions", Status: 200, Requested: "low", Target: "medium", Reason: "acceptance", Sent: "high", Effective: "unknown", Routed: testWorkerModel, Served: "deepseek-flash"}
	row.Mapped = "high"
	row.observeEffort(nil, modelkit.Observation{})
	must(t, verifyRoutes([]Route{row}, testWorkerModel, "chat/completions"))
	next := row
	next.Requested = "high"
	next.Effective = "low"
	next.Source = "conflict"
	must(t, verifyRoutes([]Route{row, next}, testWorkerModel, "chat/completions"))
	for name, change := range map[string]func(*Route){
		"missing source":   func(r *Route) { r.Source = "" },
		"wrong mapping":    func(r *Route) { r.Mapped = "medium" },
		"untrusted report": func(r *Route) { r.Reported = "private" },
		"missing effort":   func(r *Route) { r.Effective = "" },
		"invalid effort":   func(r *Route) { r.Effective = "auto" },
		"turn":             func(r *Route) { r.Turn++ },
		"policy":           func(r *Route) { r.PolicyFingerprint = digest([]byte("other")) },
		"kind":             func(r *Route) { r.Kind = "controller" },
		"reason":           func(r *Route) { r.Reason, r.Target = "revision", "high" },
	} {
		changed := next
		change(&changed)
		if verifyRoutes([]Route{row, changed}, testWorkerModel, "chat/completions") == nil {
			t.Errorf("accepted %s drift during tool continuation", name)
		}
	}
	for _, model := range []string{"", "unknown", testControllerModel, "foreign/deepseek-flash", "other"} {
		unsupported := row
		unsupported.Served = model
		if verifyRoutes([]Route{row, unsupported}, testWorkerModel, "chat/completions") == nil {
			t.Errorf("accepted missing or foreign served model %q", model)
		}
	}
}

func TestEvidenceSummaryCountsIndependentAttempts(t *testing.T) {
	zero := 0
	sent := Route{Model: testWorkerModel, Protocol: "chat/completions", Target: "medium", Sent: "high", Status: 200, Evidence: modelkit.Evidence{Source: "sent", ReasoningTokens: &zero, Issue: "none"}}
	conflict := sent
	conflict.Source, conflict.Reported, conflict.ReasoningTokens = "conflict", "low", nil
	r := &Run{Attempts: []*Attempt{
		{ID: "one", Task: "private", Status: "failed", Result: Result{Routes: []Route{sent, conflict}}},
		{ID: "two", Task: "private", Status: "done", Result: Result{Routes: []Route{sent}}},
		{ID: "copy", Task: "private", Status: "done", ReusedFrom: "two", Result: Result{Routes: []Route{sent}}},
	}}
	summary := summarize(r, evidenceFor(r))
	if len(summary.Groups) != 1 || summary.ChecksPassed || strings.Contains(string(jsonBytes(summary)), "private") {
		t.Fatal(summary)
	}
	g := summary.Groups[0]
	if g.Calls != 3 || g.Sources["conflict"] != 1 || g.Attempts["failed"] != 1 || g.Attempts["done"] != 1 || g.UsageSamples != 2 || g.Zeros != 2 {
		t.Fatal(g)
	}
}
