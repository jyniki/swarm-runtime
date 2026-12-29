package engine

import (
	"encoding/json"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestNativeGenerationUsesOnlyBoundService(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body object
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer worker" || json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != "nested/worker-v2" || body["reasoning_effort"] != "medium" || body["reasoning"] != nil {
			t.Error("unapproved route")
		}
		reply(w, 200, object{"model": "nested/worker-v2"})
	}))
	defer srv.Close()
	t.Setenv("SWARM_CONTROLLER_KEY", "controller")
	t.Setenv("SWARM_WORKER_KEY", "worker")
	t.Setenv("SWARM_CLASSIFIER_KEY", "")
	c := defaults()
	base := srv.URL + "/v1"
	c.Providers = adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", ControllerModel: "demo/boss", WorkerModel: "demo/nested/worker-v2", Controller: base, Worker: base}
	reg, err := c.registry()
	must(t, err)
	req := adapter.ProviderRequest{Agent: adapter.Jcode, Model: c.Providers.WorkerModel, Session: "turn", Target: "medium", Reason: "acceptance", Payload: []byte(`{"model":"demo/nested/worker-v2","reasoning":{"effort":"max"}}`)}
	res, d, err := reg.provider.Generate(t.Context(), req)
	must(t, err)
	res.Body.Close()
	if d.Model != "demo/nested/worker-v2" || d.Target != "medium" || d.Sent != "medium" || d.Reason != "acceptance" || calls.Load() != 1 {
		t.Fatal(d, calls.Load())
	}
	for _, agent := range []string{"", "other", adapter.Codex} {
		bad := req
		bad.Agent = agent
		if _, _, err := reg.provider.Generate(t.Context(), bad); err == nil || calls.Load() != 1 {
			t.Fatal("agent mismatch reached provider")
		}
	}
	for _, invalid := range []string{"", "bounded", "skipped"} {
		req.Reason = invalid
		if _, _, err := reg.provider.Generate(t.Context(), req); err == nil || calls.Load() != 1 {
			t.Fatal("invalid task decision reached provider")
		}
	}
}
