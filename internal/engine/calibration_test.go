package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCalibrationRequiresExactConfirmation(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	c := Config{Providers: idleProviders(t)}
	for _, args := range [][]string{nil, {"all"}, {"worker", "--yes"}, {"--confirm", "worker"}, {"controller", "--confirm", "--confirm"}} {
		if err := calibrateCLI(t.Context(), c, args); err == nil {
			t.Fatal("accepted invalid arguments", args)
		}
	}
	t.Setenv("SWARM_WORKER_KEY", "")
	r, err := calibrate(t.Context(), c, []string{"worker"})
	must(t, err)
	if r.Source != "local" || r.CheckedAt != nil || len(r.Checks) != 3 || !slices.Equal(r.Checks[1].Targets, []string{"medium", "high"}) || r.Checks[1].Status != "untested" {
		t.Fatal(r)
	}
	files, err := os.ReadDir(home())
	must(t, err)
	if len(files) != 0 {
		t.Fatal("offline matrix wrote cache files")
	}
	if err := calibrateCLI(t.Context(), c, []string{"worker", "--confirm"}); err == nil {
		t.Fatal("missing key accepted")
	}
}

func TestCalibrationNativeMappingAndScope(t *testing.T) {
	for _, tc := range []struct {
		role, wire, path, model, response string
		efforts                           []string
	}{
		{"controller", "responses", "/v1/responses", "gpt-6.3-astra", `{"model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`, []string{"low", "medium", "high", "xhigh"}},
		{"worker", "chat/completions", "/v1/chat/completions", "deepseek-flash", calibrationChatOK, []string{"low", "high", "max"}},
		{"worker", "messages", "/anthropic/v1/messages", "deepseek-flash", `{"type":"message","model":"deepseek-flash","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"OK"}]}`, []string{"low", "high", "max"}},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			t.Setenv("SWARM_HOME", t.TempDir())
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				i := int(count.Add(1)) - 1
				if i >= len(tc.efforts) || req.Method != "POST" || req.URL.RequestURI() != tc.path || req.Header.Get("Accept") != "application/json" || req.Header.Get("Cookie") != "" {
					t.Error("unexpected request")
					w.WriteHeader(400)
					return
				}
				want := object{"model": tc.model, "stream": false}
				const prompt = "Reply with exactly OK."
				if tc.wire == "responses" {
					want["input"], want["max_output_tokens"], want["store"] = prompt, 64, false
					want["reasoning"] = object{"effort": tc.efforts[i]}
				} else {
					want["messages"], want["max_tokens"] = []object{{"role": "user", "content": prompt}}, 64
					if tc.wire == "messages" {
						want["thinking"], want["output_config"] = object{"type": "enabled"}, object{"effort": tc.efforts[i]}
					} else {
						want["reasoning_effort"] = tc.efforts[i]
					}
				}
				var got object
				if json.NewDecoder(req.Body).Decode(&got) != nil || string(jsonBytes(got)) != string(jsonBytes(want)) {
					t.Error("unexpected probe body", got)
				}
				w.Header().Set("X-Request-ID", "private-upstream")
				io.WriteString(w, tc.response)
			}))
			defer srv.Close()
			c := Config{Providers: nativeEndpoints(t, srv.URL), Projects: map[string]string{"private-project": "private-location"}}
			if tc.wire == "messages" {
				c.Providers.WorkerProtocol, c.Providers.Worker = tc.wire, srv.URL+"/anthropic"
			}
			t.Setenv(map[string]string{"controller": "SWARM_WORKER_KEY", "worker": "SWARM_CONTROLLER_KEY"}[tc.role], "")
			r, err := calibrate(t.Context(), c, []string{tc.role, "--confirm"})
			must(t, err)
			if r.EffortParameter != map[string]string{"responses": "reasoning.effort", "chat/completions": "reasoning_effort", "messages": "output_config.effort"}[tc.wire] {
				t.Fatal("incorrect wire parameter", r)
			}
			if r.Source != "probe" || r.Scope != "non_streaming_text" || r.Protocol != tc.wire || r.CheckedAt == nil || len(r.Checks) != len(tc.efforts) || len(r.CapabilityID) != 64 {
				t.Fatal(r)
			}
			for i, check := range r.Checks {
				if check.Mapped != tc.efforts[i] || check.Status != "generated" {
					t.Fatal(check)
				}
			}
			cached, err := calibrate(t.Context(), c, []string{tc.role})
			must(t, err)
			if cached.Source != "cache" || !cached.CheckedAt.Equal(*r.CheckedAt) || count.Load() != int32(len(tc.efforts)) {
				t.Fatal(cached, count.Load())
			}
			if cached.Checks[len(tc.efforts)-1].Status != "generated" {
				t.Fatal("cached result truncated", cached)
			}
			data, err := os.ReadFile(filepath.Join(home(), "calibration-"+tc.role+".json"))
			must(t, err)
			for _, private := range []string{"PRIVATE_", "private-", "Reply with", "output_text", "choices", "request_id", srv.URL} {
				if strings.Contains(string(data)+string(jsonBytes(cached)), private) {
					t.Fatal("sensitive calibration data retained")
				}
			}
		})
	}
}

const calibrationChatOK = `{"model":"deepseek-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}]}`

func TestCalibrationFirstFailureReplacesOldSuccess(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 5 {
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"code":"insufficient_quota","message":"private-error"}}`)
			return
		}
		io.WriteString(w, calibrationChatOK)
	}))
	defer srv.Close()
	c := Config{Providers: nativeEndpoints(t, srv.URL)}
	args := []string{"worker", "--confirm"}
	must(t, calibrateCLI(t.Context(), c, args))
	if err := calibrateCLI(t.Context(), c, args); err == nil {
		t.Fatal("quota failure reported as success")
	}
	r, err := calibrate(t.Context(), c, args[:1])
	must(t, err)
	if calls.Load() != 5 || r.Source != "cache" || r.Checks[0].Status != "generated" || r.Checks[1].Status != "quota_exhausted" || r.Checks[2].Status != "untested" {
		t.Fatal(calls.Load(), r)
	}
	t.Setenv("SWARM_WORKER_KEY", "")
	if _, err := calibrate(t.Context(), c, args); err == nil {
		t.Fatal("missing key accepted")
	}
	r, err = calibrate(t.Context(), c, args[:1])
	must(t, err)
	if calls.Load() != 5 || r.Source != "local" || r.Checks[0].Status != "untested" {
		t.Fatal("failed preflight left a previous result", r)
	}
}

func TestCalibrationCacheExpiryAndIdentity(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, calibrationChatOK)
	}))
	defer srv.Close()
	c := Config{Providers: nativeEndpoints(t, srv.URL)}
	args := []string{"worker", "--confirm"}
	must(t, calibrateCLI(t.Context(), c, args))
	path := filepath.Join(home(), "calibration-worker.json")
	data, err := os.ReadFile(path)
	must(t, err)
	assertMiss := func(other Config) {
		t.Helper()
		r, err := calibrate(t.Context(), other, args[:1])
		must(t, err)
		if r.Source != "local" || r.CheckedAt != nil || r.Checks[0].Status != "untested" || calls.Load() != 3 {
			t.Fatal(r, calls.Load())
		}
	}
	for _, change := range []func(*Config){
		func(v *Config) { v.Providers.Worker = "http://127.0.0.1:1/v1" },
		func(v *Config) { v.Providers.WorkerModel = "deepseek/other" },
		func(v *Config) { v.Providers.WorkerProtocol = "responses" },
		func(v *Config) { v.keySources.worker = "DEEPSEEK_API_KEY" },
		func(v *Config) { v.Instance = "other" },
	} {
		other := c
		change(&other)
		assertMiss(other)
	}
	for _, edit := range []func(*calibrationCache){
		func(v *calibrationCache) { v.Binding = strings.Repeat("0", 64) },
		func(v *calibrationCache) { v.CheckedAt = time.Now().Add(-24 * time.Hour) },
		func(v *calibrationCache) { v.CheckedAt = time.Now().Add(time.Hour) },
		func(v *calibrationCache) { v.Statuses[0] = "private-reply" },
		func(v *calibrationCache) { v.Statuses[0] = "rejected" },
		func(v *calibrationCache) { v.Statuses = v.Statuses[:1] },
	} {
		var entry calibrationCache
		must(t, decode(data, &entry))
		edit(&entry)
		must(t, atomicFile(path, jsonBytes(entry)))
		assertMiss(c)
	}
	must(t, atomicFile(path, []byte("{")))
	assertMiss(c)
	must(t, atomicFile(path, data))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := calibrate(ctx, c, args); err == nil || calls.Load() != 3 {
		t.Fatal("cancelled calibration ran")
	}
	assertMiss(c)
}
