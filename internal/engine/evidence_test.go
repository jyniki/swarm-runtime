package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestDelayedUsageNeverReassignsAmbiguousReceipts(t *testing.T) {
	c, _ := fixture(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	must(t, os.WriteFile(filepath.Join(bin, "magpie"), []byte(`#!/bin/sh
[ "$*" = "usage --csv --last 2h" ] || exit 1
echo read >> queries
echo requested_model,response_id,served_model,effort
if [ -e previous ]; then
 echo group/swarm-worker,late,deepseek-flash,high
else
 touch previous
 echo group/swarm-worker,duplicate,deepseek-flash,low
fi
echo group/swarm-worker,duplicate,deepseek-flash,low
`), 0700))
	rows := []Route{{Model: routing.WorkerGroup, Response: "duplicate", Status: 200}, {Model: routing.WorkerGroup, Response: "late", Status: 200}, {Model: routing.WorkerGroup, Response: "missing", Status: 200}}
	enrich(t.Context(), c, rows)
	attempts, err := os.ReadFile(filepath.Join(home(), "queries"))
	must(t, err)
	if string(attempts) != "read\nread\n" || rows[0].Served != "" || rows[1].Served != "deepseek-flash" || rows[1].Sent != "high" || rows[2].Served != "" {
		t.Fatal(rows, string(attempts))
	}
}
