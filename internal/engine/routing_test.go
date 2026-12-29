package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const (
	testControllerModel = "openai/gpt-6.3-astra"
	testWorkerModel     = "deepseek/deepseek-flash"
	testClassifierModel = "swarm/task-v2"
)

func nativeEndpoints(t *testing.T, url string) adapter.Endpoints {
	t.Helper()
	for _, role := range []string{"CONTROLLER", "WORKER"} {
		t.Setenv("SWARM_"+role+"_KEY", "PRIVATE_"+role)
	}
	base := url + "/v1"
	return adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", ControllerModel: testControllerModel, WorkerModel: testWorkerModel, Controller: base, Worker: base}
}
func idleProviders(t *testing.T) adapter.Endpoints {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected provider I/O: %s", r.URL.Path)
		w.WriteHeader(503)
	}))
	t.Cleanup(srv.Close)
	return nativeEndpoints(t, srv.URL)
}
func TestPreflightAndDrift(t *testing.T) {
	c, _ := fixture(t)
	c.Providers = idleProviders(t)
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()
	status, checks, err := probeRoutes(ctx, c)
	must(t, err)
	if status.Fingerprint == "" || status.Version != "native/6" || status.Worker.Status != "configured" || status.Controller.Status != "configured" || status.Classifier != testClassifierModel || status.Worker.Model != testWorkerModel || status.Controller.Model != testControllerModel || len(checks) != 2 {
		t.Fatal(status, checks)
	}
	for i, stage := range []string{"controller", "worker"} {
		if checks[i].Stage != stage || checks[i].Code != "ok" {
			t.Fatal(checks)
		}
	}
	if strings.Contains(string(jsonBytes(status)), "PRIVATE_") {
		t.Fatal("key leaked into status")
	}
	if _, err := newRelay(ctx, c, &Run{ModelPolicy: "different"}, &Attempt{Kind: "worker"}); err == nil {
		t.Fatal("policy drift accepted")
	}
	for _, field := range []string{"controller", "worker"} {
		changed := c
		switch field {
		case "controller":
			changed.Providers.Controller = "https://example.invalid/v1"
		case "worker":
			changed.Providers.Worker = "https://example.invalid/v1"
		}
		other, err := checkRoutes(ctx, changed)
		must(t, err)
		if other.Fingerprint == status.Fingerprint {
			t.Errorf("%s endpoint drift accepted", field)
		}
	}
}
func TestBindingsRequiredOnDisk(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	must(t, initConfig(t.Context(), nil))
	orig, err := config()
	must(t, err)
	if orig.ProviderProfile != adapter.Native || orig.Providers != (adapter.Endpoints{}) {
		t.Fatal("incorrect provider defaults")
	}
	var cfg object
	must(t, json.Unmarshal(jsonBytes(orig), &cfg))
	for _, field := range []string{"providers", "commander_adapter", "worker_adapter", "provider_profile"} {
		original := cfg[field]
		delete(cfg, field)
		must(t, atomicFile(filepath.Join(home(), "config.json"), jsonBytes(cfg)))
		if _, err := config(); err == nil {
			t.Fatalf("allowed missing %s", field)
		}
		cfg[field] = original
	}
	cfg["providers"].(map[string]any)["fallback"] = "other"
	must(t, atomicFile(filepath.Join(home(), "config.json"), jsonBytes(cfg)))
	if _, err := config(); err == nil {
		t.Fatal("fallback accepted")
	}
}
func TestRoleRelay(t *testing.T) {
	c, _ := fixture(t)
	c.MaxRequests = 2
	r := &Run{ID: uid(), ModelPolicy: "synthetic", Request: Request{Goal: strings.Repeat("任务", 256)}}
	must(t, os.MkdirAll(runDir(r.ID), 0700))
	ctx := t.Context()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		var body object
		if json.NewDecoder(q.Body).Decode(&body) != nil || body["model"] != "gpt-6.3-astra" || string(jsonBytes(body["reasoning"])) != `{"effort":"high"}` || q.URL.Path != "/v1/responses" || q.Header.Get("Authorization") != "Bearer PRIVATE_CONTROLLER" {
			t.Error("bad controller routing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"response.completed","response":{"id":"resp","status":"completed","output":[{"content":[{"type":"output_text","text":"ok"}]}],"model":"gpt-6.3-astra","usage":{"total_tokens":9}}}`)
		fmt.Fprintln(w)
	}))
	defer srv.Close()
	c.Providers = nativeEndpoints(t, srv.URL)
	p, err := serveRelay(ctx, c, r, &Attempt{Kind: "plan", ID: uid()})
	must(t, err)
	defer p.close()
	send := func(modelID, effort string) int {
		req, e := http.NewRequestWithContext(ctx, "POST", p.addr+"/responses", strings.NewReader(fmt.Sprintf(`{"model":%q,"reasoning":{"effort":%q}}`, modelID, effort)))
		must(t, e)
		req.Header.Set("Authorization", "Bearer "+p.token)
		res, e := http.DefaultClient.Do(req)
		must(t, e)
		defer res.Body.Close()
		_, e = io.Copy(io.Discard, res.Body)
		must(t, e)
		return res.StatusCode
	}
	if send(testWorkerModel, "high") != 400 || send(testControllerModel, "none") != 400 || countRequests(r.ID) != 0 {
		t.Fatal("invalid override consumed budget")
	}
	if send(testControllerModel, "low") != 200 || send(testControllerModel, "medium") != 200 || send(testControllerModel, "low") != 403 || countRequests(r.ID) != 2 || calls.Load() != 2 {
		t.Fatal("wrong reservation or call count", countRequests(r.ID), calls.Load(), p.snapshot())
	}
	rows := p.snapshot()
	if len(rows) != 2 || verifyRoutes(rows, testControllerModel, "responses") != nil || rows[0].Kind != "controller" || rows[0].Requested != "low" || rows[0].Target != "high" || rows[0].Sent != "high" || rows[0].Effective != "unknown" || rows[0].Tokens != 9 || rows[0].Served != "gpt-6.3-astra" || rows[1].Requested != "medium" || rows[1].Sent != "high" || rows[0].Reason != "complex_goal" || rows[1].Reason != rows[0].Reason {
		t.Fatal(rows)
	}
}
func TestDirectProviderInputBoundaries(t *testing.T) {
	ctx := t.Context()
	const checkID = "aaaaaaaa-1111-4444-8888-123456789abc"
	c, _ := fixture(t)
	c.Providers = idleProviders(t)
	for _, stage := range []string{"controller", "worker"} {
		name := "SWARM_" + strings.ToUpper(stage) + "_KEY"
		for i, value := range []string{"Dummy", "placeholder", "UNUSED", "none", "not-needed", "empty", "local", "gateway", "eyJdemo", "header.payload.signature", "eyJdemo.payload.signature", "bad input", "bad\n", "非英文", strings.Repeat("x", 16385)} {
			t.Setenv(name, value)
			if _, err := discoverModels(ctx, []string{stage, c.Providers.Controller}); err == nil {
				t.Fatalf("%s discovery accepted input %d", stage, i)
			}
			if _, err := (nativeProviderAdapter{endpoints: c.Providers}).checkCatalog(ctx); err == nil {
				t.Fatalf("catalog accepted input %d", i)
			}
			if _, err := draftInference(ctx, []string{stage, c.Providers.Controller, "demo/model", checkID, "--confirm"}); err == nil {
				t.Fatalf("%s draft accepted input %d", stage, i)
			}
			if _, err := (nativeProviderAdapter{endpoints: c.Providers}).checkInference(ctx, stage, checkID); err == nil {
				t.Fatalf("%s check accepted input %d", stage, i)
			}
			if res, err := (nativeProviderAdapter{endpoints: c.Providers}).nativePost(ctx, stage, "/responses", "application/json", nil, checkID); err == nil {
				res.Body.Close()
				t.Fatalf("%s sent input %d", stage, i)
			}
		}
		for _, value := range []string{"demo.key_2-3+=", strings.Repeat("k", 16384)} {
			t.Setenv(name, value)
			if _, err := checkRoutes(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRouteAdmissionDiagnostics(t *testing.T) {
	for i, stage := range []string{"controller", "worker"} {
		for _, code := range []string{"missing_key", "invalid_key", "missing_endpoint", "invalid_endpoint"} {
			t.Run(stage+"/"+code, func(t *testing.T) {
				c, _ := fixture(t)
				c.Providers = idleProviders(t)
				endpoint := []*string{&c.Providers.Controller, &c.Providers.Worker}[i]
				switch code {
				case "missing_key":
					t.Setenv("SWARM_"+strings.ToUpper(stage)+"_KEY", "")
				case "invalid_key":
					t.Setenv("SWARM_"+strings.ToUpper(stage)+"_KEY", "eyJPRIVATE_SENTINEL.session.value")
				case "missing_endpoint":
					*endpoint = ""
				case "invalid_endpoint":
					*endpoint = "https://PRIVATE_USER:PRIVATE_PASS@example.invalid/v1"
				}
				status, checks, err := probeRoutes(t.Context(), c)
				if err == nil || len(checks) != 2 || checks[i].Stage != stage || checks[i].Code != code || status.Fingerprint != "" || strings.Contains(err.Error()+string(jsonBytes(checks))+string(jsonBytes(status)), "PRIVATE_") {
					t.Fatal("wrong or unredacted diagnosis", stage, code)
				}
				en := start(t, c)
				run, err := en.create(t.Context(), Request{Project: "sample", Goal: "must never dispatch", Commander: "codex", Policy: &GoalPolicy{Autonomy: "L0"}}, "deny")
				if run != nil || err == nil || !strings.Contains(err.Error(), code) || strings.Contains(err.Error(), "PRIVATE_") {
					t.Fatal(run, err)
				}
				ids, err := en.store.db.IDs(false)
				must(t, err)
				if len(ids) != 0 {
					t.Fatal("rejected preflight created run", ids)
				}
			})
		}
	}
}
func TestManualReplayWithoutProviders(t *testing.T) {
	c, _ := fixture(t)
	en := start(t, c)
	ctx := t.Context()
	manual := makeRun(task("a", "one", "a"))
	run, e := en.create(ctx, manual, "manual")
	must(t, e)
	waitFor(t, en, run.ID, "awaiting_review")
	replay, e := en.create(ctx, manual, "manual")
	must(t, e)
	if replay.ID != run.ID || countRequests(run.ID) != 0 {
		t.Fatal("manual replay changed or spent budget")
	}
}
