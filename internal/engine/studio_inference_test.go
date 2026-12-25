package engine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestStudioInference(t *testing.T) {
	t.Setenv("SWARM_CONTROLLER_KEY", "fixture-controller")
	t.Setenv("SWARM_WORKER_KEY", "fixture-worker")
	const valid = `{"model":"worker","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}]}`
	for _, test := range []struct {
		name       string
		code       int
		body, want string
	}{
		{"generated", 200, valid, "generated"},
		{"different model", 200, strings.Replace(valid, "worker", "other", 1), "model_mismatch"},
		{"empty", 200, `{}`, "unknown"},
		{"incomplete", 200, strings.Replace(valid, "stop", "length", 1), "unknown"},
		{"wrong channel", 200, `{"model":"worker","status":"completed","output":[]}`, "unknown"},
		{"error", 200, `{"error":{"message":"private"},` + valid[1:], "unknown"},
		{"unexpected", 200, strings.Replace(valid, "OK", "private", 1), "unknown"},
		{"oversize", 200, valid + strings.Repeat(" ", 70000), "unknown"},
		{"unauthorized", 401, "private", "unauthorized"}, {"forbidden", 403, "private", "forbidden"},
		{"unknown limit", 429, "private", "limit_unspecified"},
		{"quota", 429, `{"error":{"code":"insufficient_quota","message":"private"}}`, "quota_exhausted"},
		{"rate", 429, `{"error":{"code":"rate_limit_exceeded"}}`, "rate_limited"},
		{"generic", 429, `{"error":{"type":"rate_limit_error","message":"insufficient_quota"}}`, "limit_unspecified"},
		{"conflict", 429, `{"error":{"type":"insufficient_quota","code":"rate_limit_exceeded"}}`, "limit_unspecified"},
		{"oversize limit", 429, `{"error":{"type":"usage_limit_reached"}}` + strings.Repeat(" ", 65536), "limit_unspecified"},
		{"auth takes precedence", 401, `{"error":{"type":"usage_limit_reached"}}`, "unauthorized"},
		{"redirect", 307, "private", "redirect"}, {"invalid", 400, "private", "rejected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer fixture-worker" || r.URL.Path != "/v1/chat/completions" {
					t.Error("wrong destination")
				}
				w.Header().Set("Location", "/forward")
				w.WriteHeader(test.code)
				io.WriteString(w, test.body)
			}))
			defer server.Close()
			base := server.URL + "/v1"
			ep := adapter.Endpoints{Controller: base, Worker: base, ControllerModel: "vendor/plan", WorkerModel: "vendor/worker"}
			if _, err := checkInference(t.Context(), ep, "other"); err == nil {
				t.Fatal("accepted unknown role")
			}
			row, err := checkInference(t.Context(), ep, "worker")
			if err != nil || row.Status != test.want || calls.Load() != 1 || row.Model != ep.WorkerModel || row.Role != "worker" {
				t.Fatal(row, err, calls.Load())
			}
		})
	}
}

func TestStudioInferenceTimeout(t *testing.T) {
	t.Setenv("SWARM_CONTROLLER_KEY", "fixture-controller")
	t.Setenv("SWARM_WORKER_KEY", "fixture-worker")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body); <-r.Context().Done() }))
	defer server.Close()
	base := server.URL + "/v1"
	ep := adapter.Endpoints{Controller: base, Worker: base, ControllerModel: "vendor/plan", WorkerModel: "vendor/worker"}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if row, err := checkInference(ctx, ep, "controller"); err != nil || row.Status != "timeout" {
		t.Fatal(row, err)
	}
}
