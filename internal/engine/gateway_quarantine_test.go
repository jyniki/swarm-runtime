package engine

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/internal/store"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestGatewayQuarantineQuestionNoReservation(t *testing.T) {
	en, r := questionFixture(t)
	must(t, atomicFile(gatewayBlockPath(), []byte("blocked\n")))
	callQuestion(t, en.api("test-local-token"), "runs/"+r.ID+"/questions", askID, questionInput{"status?", 1, 1, 1}, http.StatusServiceUnavailable)
	_, _, err := en.questionByID(askID, en.c.Grants[0].Digest)
	if !errors.Is(err, store.ErrNotFound) || countRequests(r.ID) != 0 {
		t.Fatalf("blocked question persisted or spent budget: %v, %d", err, countRequests(r.ID))
	}
}

func TestGatewayQuarantineBlocksLiveRelayAndNewWork(t *testing.T) {
	c, _ := fixture(t)
	ctx := t.Context()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	c.Magpie = srv.URL + "/v1"
	r := &Run{ID: uid(), ModelPolicy: "synthetic"}
	must(t, os.MkdirAll(runDir(r.ID), 0700))
	p, err := serveRelay(ctx, c, r, &Attempt{Kind: "plan", ID: uid()})
	must(t, err)
	defer p.close()
	must(t, atomicFile(filepath.Join(home(), "gateway.blocked"), []byte("failed")))
	req, err := http.NewRequestWithContext(ctx, "POST", p.addr+"/responses", strings.NewReader(`{"model":"group/swarm-controller","reasoning":{"effort":"low"}}`))
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != 503 || calls.Load() != 0 || countRequests(r.ID) != 0 {
		t.Errorf("relay: status=%d posts=%d reserved=%d", res.StatusCode, calls.Load(), countRequests(r.ID))
	}
	registry, err := c.registry()
	must(t, err)
	for _, group := range []string{routing.ControllerGroup, routing.WorkerGroup} {
		response, err := registry.provider.Generate(ctx, adapter.ProviderRequest{Group: group, Session: uid(), Payload: []byte(`{}`)})
		if response != nil {
			response.Body.Close()
		}
		if err == nil || calls.Load() != 0 {
			t.Errorf("%s sent a blocked request", group)
		}
	}
	c.Magpie = simulatedGateway(t, t.TempDir())
	if _, _, e := probeRoutes(ctx, c); e != nil {
		t.Fatalf("configuration diagnosis unavailable: %v", e)
	}
	en := start(t, c)
	if run, e := en.create(ctx, Request{Project: "sample", Goal: "model", Commander: "codex"}, "denied"); e == nil || run != nil {
		t.Error("model run created during quarantine")
	}
	manual := makeRun(task("a", "one", "a"))
	run, e := en.create(ctx, manual, "manual")
	must(t, e)
	waitFor(t, en, run.ID, "awaiting_review")
	replay, e := en.create(ctx, manual, "manual")
	must(t, e)
	if replay.ID != run.ID {
		t.Fatal("replay changed")
	}
}
