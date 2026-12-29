package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestStudioCatalogScope(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/v1/models" || r.ContentLength != 0 {
			t.Errorf("unexpected catalog request")
		}
		switch r.Header.Get("Authorization") {
		case "Bearer test-common":
			io.WriteString(w, `{"data":[{"id":"plan"},{"id":"vendor/nested/work"},{"id":"private-extra"}]}`)
		case "Bearer test-worker":
			w.WriteHeader(403)
			io.WriteString(w, "private response")
		default:
			t.Error("wrong credential")
		}
	}))
	defer server.Close()
	base := server.URL + "/v1"
	endpoints := adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", Controller: base, Worker: base + "/", ControllerModel: "vendor/plan", WorkerModel: "vendor/nested/work"}
	for _, name := range []string{"SWARM_CONTROLLER_KEY", "SWARM_WORKER_KEY"} {
		t.Setenv(name, "test-common")
	}
	t.Setenv("SWARM_WORKER_KEY", "")
	if _, err := (nativeProviderAdapter{endpoints: endpoints}).checkCatalog(t.Context()); err == nil || calls.Load() != 0 {
		t.Fatal("partial check before all credentials were confirmed")
	}
	t.Setenv("SWARM_WORKER_KEY", "test-common")
	rows, err := (nativeProviderAdapter{endpoints: endpoints}).checkCatalog(t.Context())
	if err != nil || calls.Load() != 1 || len(rows) != 2 || rows[0].Status != "listed" || rows[1].Status != "listed" {
		t.Fatal(rows, err, calls.Load())
	}
	t.Setenv("SWARM_WORKER_KEY", "test-worker")
	rows, err = (nativeProviderAdapter{endpoints: endpoints}).checkCatalog(t.Context())
	if err != nil || calls.Load() != 3 || len(rows) != 2 || rows[1].Status != "forbidden" || rows[0].Status != "listed" {
		t.Fatal(rows, err, calls.Load())
	}
	if data := string(jsonBytes(rows)); strings.Contains(data, "private") || strings.Contains(data, "test-") || strings.Contains(data, base) {
		t.Fatal("leaked credential, URL or provider data")
	}
}

func TestStudioCatalogResponses(t *testing.T) {
	for _, tc := range []struct {
		code       int
		body, want string
	}{
		{401, "private", "unauthorized"}, {403, "", "forbidden"}, {429, "", "limit_unspecified"},
		{429, `{"error":{"type":"usage_limit_reached"}}`, "quota_exhausted"},
		{429, `{"error":{"code":"rate_limit_exceeded"}}`, "rate_limited"},
		{429, `{"error":{"message":"insufficient_quota"}}`, "limit_unspecified"},
		{403, `{"error":{"code":"insufficient_quota"}}`, "forbidden"},
		{404, "", "unsupported"}, {405, "", "unsupported"}, {500, "", "unknown"}, {302, "", "redirect"},
		{200, `{"data":[]}`, "not_listed"}, {200, `{"data":null}`, "unknown"}, {200, `{"data":[{"id":"test"},{}]}`, "unknown"}, {200, `{"data":[{"id":"test"}],"error":"bad"}`, "unknown"}, {200, `{"data":[]} trailing`, "unknown"}, {200, `{"data":[]}` + strings.Repeat(" ", 2<<20), "unknown"},
	} {
		t.Run(fmt.Sprint(tc.code, tc.want), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			result := readCatalog(t.Context(), server.URL, "fixture")
			if got := result.forModel("p/test"); got != tc.want || calls.Load() != 1 {
				t.Fatal(got, calls.Load())
			}
		})
	}
}

func TestStudioCatalogTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if got := readCatalog(ctx, server.URL, "fixture").forModel("p/test"); got != "timeout" {
		t.Fatal(got)
	}
}

func TestStudioDiscoverModelsBeforeSetup(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture-key" || r.ContentLength != 0 {
			t.Error("unexpected request")
		}
		io.WriteString(w, `{"data":[{"id":"vendor/work"},{"id":"a"},{"id":"a"},{"id":"fixture-key"},{"id":"bad id"},{"id":"sk-redacted"}]}`)
	}))
	defer server.Close()
	t.Setenv("SWARM_CONTROLLER_KEY", "fixture-key")
	t.Setenv("SWARM_WORKER_KEY", "")
	base := server.URL + "/v1/"
	for _, args := range [][]string{{"worker", base}, {"controller", base + "wrong"}, {"controller", base, "extra"}, {"bogus", base}} {
		if _, err := discoverModels(t.Context(), args); err == nil || calls.Load() != 0 {
			t.Fatal("invalid input sent request")
		}
	}
	got, err := discoverModels(t.Context(), []string{"controller", base})
	if err != nil || calls.Load() != 1 || got.Status != "ok" || got.Protocol != Protocol || got.Role != "controller" || strings.Join(got.Models, ",") != "a,vendor/work" || strings.Contains(string(jsonBytes(got)), "fixture-key") {
		t.Fatal("unexpected catalog receipt")
	}
}
