package engine

import (
	"context"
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
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
)

func simulatedGateway(t *testing.T, bin string) string {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(bin, "magpie"), []byte(`#!/bin/sh
case "$1" in
 --version) echo 'magpie fixture';;
 provider)
  case "$2" in
   fallback)
    test "$#" = 3 || exit 2
    echo "$3 has no fallback · magpie provider fallback $3 <provider/model>…";;
   openai) echo 'errors pass';;
   jevgo) echo 'models 1 exposed of 0 from models.dev'; echo '   jevgo/jev-latest';;
   *) exit 3;;
  esac;;
 group)
  case "$2" in
   swarm-controller) model=openai/gpt-6.3-astra;;
   swarm-worker) model=deepseek/deepseek-flash;;
   *) exit 3;;
  esac
  printf '%s group/%s\nrouting order\nstays turn\nmodels 1 %s\neffort auto\nclassifier jevgo/jev-latest\n' "$2" "$2" "$model";;
 *) exit 4;;
esac
`), 0700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SWARM_MAGPIE_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != "GET" {
			t.Errorf("unexpected inference: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var data []map[string]any
		for _, id := range []string{routing.ControllerGroup, routing.WorkerGroup, routing.ControllerModel, routing.WorkerModel} {
			data = append(data, map[string]any{"id": id, "reasoning_levels": []string{"low", "high"}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}
func TestPreflightAndDrift(t *testing.T) {
	c, _ := fixture(t)
	bin := t.TempDir()
	c.Magpie = simulatedGateway(t, bin)
	ctx := t.Context()
	status, err := checkRoutes(ctx, c)
	must(t, err)
	if status.Fingerprint == "" || len(status.Worker.Levels) != 2 {
		t.Fatal(status)
	}
	if _, err := newRelay(ctx, c, &Run{ModelPolicy: "different"}, &Attempt{Kind: "worker"}); err == nil {
		t.Fatal("policy drift accepted")
	}
	raw, err := magpieRead(ctx, c, "group", "swarm-worker")
	must(t, err)
	for _, pair := range [][2]string{{"stays turn", "stays off"}, {routing.WorkerModel, routing.ControllerModel}, {routing.WorkerModel, routing.WorkerModel + ":max"}, {"models 1", "models 2"}, {"effort auto", "effort agent"}, {routing.Classifier, "other, " + routing.Classifier}, {routing.Classifier, routing.Classifier + "\nrule intent"}} {
		if routing.Conforms(strings.ReplaceAll(string(raw), pair[0], pair[1]), status.Worker) {
			t.Fatal("unsafe group", pair)
		}
	}
	must(t, os.Remove(filepath.Join(bin, "magpie")))
	t.Setenv("PATH", bin)
	if _, err := checkRoutes(ctx, c); err == nil {
		t.Fatal("unknown classifier accepted")
	}
}
func TestBindingsRequiredOnDisk(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	must(t, initConfig(t.Context(), nil))
	originalConfig, err := config()
	must(t, err)
	var cfg map[string]any
	must(t, json.Unmarshal(jsonBytes(originalConfig), &cfg))
	for _, field := range []string{"magpie", "controller_group", "worker_group", "commander_adapter", "worker_adapter", "provider_profile"} {
		original := cfg[field]
		delete(cfg, field)
		must(t, atomicFile(filepath.Join(home(), "config.json"), jsonBytes(cfg)))
		if _, err := config(); err == nil {
			t.Fatalf("allowed missing %s", field)
		}
		cfg[field] = original
	}
}
func TestRoleRelay(t *testing.T) {
	c, _ := fixture(t)
	c.MaxRequests = 4
	r := &Run{ID: uid(), ModelPolicy: "synthetic"}
	must(t, os.MkdirAll(runDir(r.ID), 0700))
	ctx := t.Context()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(q.Body)
		if !strings.Contains(string(body), "effort") || q.URL.Path != "/v1/responses" || q.Header.Get("X-Session-Id") == "" {
			t.Errorf("bad routing: %s %s", q.URL.Path, body)
		}
		w.Header().Set("X-Magpie-Classifier-Effort", "high")
		w.Header().Set("X-Magpie-Classifier-Status", "ok")
		w.Header().Set("X-Magpie-Sent-Effort", "medium")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"response.completed","response":{"id":"resp","status":"completed","output":[{"content":[{"type":"output_text","text":"ok"}]}],"model":"gpt-6.3-astra","usage":{"total_tokens":9}}}`)
		fmt.Fprintln(w)
	}))
	defer srv.Close()
	c.Magpie = srv.URL + "/v1"
	p, err := serveRelay(ctx, c, r, &Attempt{Kind: "plan", ID: uid()})
	must(t, err)
	defer p.close()
	send := func(group, effort string) int {
		req, e := http.NewRequestWithContext(ctx, "POST", p.addr+"/responses", strings.NewReader(fmt.Sprintf(`{"model":%q,"reasoning":{"effort":%q}}`, group, effort)))
		must(t, e)
		req.Header.Set("Authorization", "Bearer "+p.token)
		res, e := http.DefaultClient.Do(req)
		must(t, e)
		defer res.Body.Close()
		_, e = io.Copy(io.Discard, res.Body)
		must(t, e)
		return res.StatusCode
	}
	if send(routing.WorkerGroup, "high") != 400 || send(routing.ControllerGroup, "none") != 400 || countRequests(r.ID) != 0 {
		t.Fatal("invalid override consumed budget")
	}
	if send(routing.ControllerGroup, "low") != 200 || send(routing.ControllerGroup, "medium") != 200 || send(routing.ControllerGroup, "low") != 403 || countRequests(r.ID) != 4 || calls.Load() != 2 {
		t.Fatal("budget bypass")
	}
	rows := p.snapshot()
	if len(rows) != 2 || verifyRoutes(rows, routing.ControllerModel) != nil || rows[0].Kind != "controller" || rows[0].Requested != "low" || rows[0].Target != "high" || rows[0].Sent != "medium" || rows[0].Effective != "unknown" || rows[0].Tokens != 9 || rows[0].Served != "gpt-6.3-astra" {
		t.Fatal(rows)
	}
}
func TestUnambiguousUsageOnly(t *testing.T) {
	header := "requested_model,request_id,response_id,effort,served_model,sent_model,cost_usd\n"
	row := "group/swarm-worker,key,resp,high,deepseek-flash,deepseek-flash,0\n"
	rows := []Route{{Kind: "worker", Model: routing.WorkerGroup, Request: "key", Response: "resp", Status: 200}}
	mergeUsage(rows, header+row+row)
	if rows[0].CostKnown || rows[0].Served != "" {
		t.Fatal("ambiguous evidence")
	}
	mergeUsage(rows, header+row)
	if !rows[0].CostKnown || rows[0].Served != "deepseek-flash" || rows[0].Sent != "high" {
		t.Fatal(rows)
	}
	rows[0].Served = "alien"
	if verifyRoutes(rows, routing.WorkerModel) == nil {
		t.Fatal("foreign served model")
	}
}

func TestRouteAdmissionDiagnostics(t *testing.T) {
	for _, tc := range []struct{ fault, code string }{
		{"extra member", "binding_mismatch"}, {"classifier in description", "classifier_missing"},
		{"provider retries", "controller_errors_unverified"},
		{"wrong", "binding_mismatch"}, {"missing", "missing_group"}, {"cli", "cli_failed"}, {"down", "http_503"}, {"invalid", "invalid_catalog"},
		{"duplicate levels", "invalid_levels"}, {"empty level", "invalid_levels"}, {"padded level", "invalid_levels"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			c, _ := fixture(t)
			bin := t.TempDir()
			c.Magpie = simulatedGateway(t, bin)
			switch tc.fault {
			case "extra member", "classifier in description", "provider retries":
				path := filepath.Join(bin, "magpie")
				raw, err := os.ReadFile(path)
				must(t, err)
				from, to := "models 1 %s", "models 1 %s openai/other"
				if tc.fault == "classifier in description" {
					from, to = "   jevgo/jev-latest", "   jevgo/other  jevgo/jev-latest"
				} else if tc.fault == "provider retries" {
					from, to = "errors pass", "errors magpie PRIVATE_OUTPUT"
				}
				must(t, os.WriteFile(path, []byte(strings.Replace(string(raw), from, to, 1)), 0700))
			case "cli", "wrong":
				path := filepath.Join(bin, "magpie")
				raw, err := os.ReadFile(path)
				must(t, err)
				replacement := "model=other"
				if tc.fault == "cli" {
					replacement = "echo PRIVATE_OUTPUT; exit 1"
				}
				must(t, os.WriteFile(path, []byte(strings.Replace(string(raw), "model="+routing.WorkerModel, replacement, 1)), 0700))
			default:
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/v1/models" || r.Method != "GET" {
						t.Error("unexpected model request")
					}
					switch tc.fault {
					case "missing":
						fmt.Fprint(w, `{"data":[]}`)
					case "down":
						http.Error(w, "PRIVATE_OUTPUT", 503)
					case "invalid":
						fmt.Fprint(w, "PRIVATE_OUTPUT")
					case "duplicate levels", "empty level", "padded level":
						bad := map[string][]string{
							"duplicate levels": {"low", "high", "low"},
							"empty level":      {"low", ""},
							"padded level":     {"\u3000high", "low"},
						}[tc.fault]
						controller, worker := []string{"low", "high"}, bad
						if tc.fault == "empty level" {
							controller, worker = worker, controller
						}
						json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
							{"id": routing.ControllerGroup, "reasoning_levels": controller},
							{"id": routing.ControllerModel, "reasoning_levels": controller},
							{"id": routing.WorkerGroup, "reasoning_levels": worker},
							{"id": routing.WorkerModel, "reasoning_levels": worker},
						}})
					}
				}))
				defer srv.Close()
				c.Magpie = srv.URL + "/v1"
			}
			en := start(t, c)
			run, err := en.create(t.Context(), Request{Project: "sample", Goal: "must never dispatch"}, "deny")
			if run != nil || err == nil || !strings.Contains(err.Error(), tc.code) || strings.Contains(err.Error(), "PRIVATE_OUTPUT") {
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

func TestRejectProviderFallbackBeforeRun(t *testing.T) {
	for _, provider := range []string{"openai", "deepseek", "jevgo"} {
		t.Run(provider, func(t *testing.T) {
			c, _ := fixture(t)
			bin := t.TempDir()
			c.Magpie = simulatedGateway(t, bin)
			path := filepath.Join(bin, "magpie")
			raw, err := os.ReadFile(path)
			must(t, err)
			bad := strings.Replace(string(raw), "fallback)", `fallback) if [ "$3" = "`+provider+`" ]; then echo 'falls back to PRIVATE_OUTPUT'; exit 0; fi`, 1)
			must(t, os.WriteFile(path, []byte(bad), 0700))
			en := start(t, c)
			run, err := en.create(t.Context(), Request{Project: "sample", Goal: "fixed models only"}, "reject")
			if run != nil || err == nil || !strings.Contains(err.Error(), "fallback/"+provider+": fallback_unverified") || strings.Contains(err.Error(), "PRIVATE_OUTPUT") {
				t.Fatalf("admitted=%v, error=%v", run != nil, err)
			}
			ids, err := en.store.db.IDs(false)
			must(t, err)
			if len(ids) != 0 {
				t.Fatal("unexpected dispatch")
			}
		})
	}
}

func TestProbeIsolationAndDeadline(t *testing.T) {
	c, _ := fixture(t)
	bin := t.TempDir()
	c.Magpie = simulatedGateway(t, bin)
	base, err := checkRoutes(t.Context(), c)
	must(t, err)
	path := filepath.Join(bin, "magpie")
	raw, err := os.ReadFile(path)
	must(t, err)
	// Require the worker probe to start before the provider can finish.
	script := strings.Replace(string(raw), "jevgo) echo", `jevgo) while [ ! -e worker_started ]; do sleep 0.02; done; echo`, 1)
	script = strings.Replace(script, "swarm-worker) model=", "swarm-worker) touch worker_started; model=", 1)
	must(t, os.WriteFile(path, []byte(script), 0700))
	status, checks, err := probeRoutes(t.Context(), c)
	must(t, err)
	if len(checks) != 9 || checks[3].Stage != "controller_errors" || status.Fingerprint != base.Fingerprint {
		t.Fatal("diagnostics changed policy", status, checks)
	}
	script = strings.Replace(string(raw), "jevgo) echo", "jevgo) sleep 10; echo", 1)
	must(t, os.WriteFile(path, []byte(script), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	status, checks, err = probeRoutes(ctx, c)
	if err == nil || status.Fingerprint != "" || len(checks) != 9 || checks[2].Code != "timeout" || status.Worker.Status != "configured" || status.Controller.Status != "configured" {
		t.Fatal("bad partial timeout", status, checks, err)
	}
}
