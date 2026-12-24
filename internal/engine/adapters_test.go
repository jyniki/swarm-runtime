package engine

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestBuildAdapterRegistryUsesExplicitBindings(t *testing.T) {
	c, _ := fixture(t)
	c.Providers = idleProviders(t)
	registry, err := buildAdapterRegistry(c)
	if err != nil {
		t.Fatal(err)
	}
	if registry.commander.Name() != adapter.Codex || registry.worker(workerSession{}).Name() != adapter.Jcode || registry.provider.Name() != adapter.Native {
		t.Fatalf("unexpected registry bindings: %s/%s/%s", registry.commander.Name(), registry.worker(workerSession{}).Name(), registry.provider.Name())
	}
	if _, err := newRelay(t.Context(), c, &Run{ModelPolicy: ""}, &Attempt{Kind: "worker"}); err == nil {
		t.Fatal("provider relay unexpectedly bypassed route preflight")
	}
}

func TestBuildAdapterRegistryRejectsUnknownBindings(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Config)
	}{
		{"commander", func(c *Config) { c.CommanderAdapter = "claude" }},
		{"worker", func(c *Config) { c.WorkerAdapter = "aider" }},
		{"provider", func(c *Config) { c.ProviderProfile = "ollama" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := defaults()
			tc.edit(&c)
			if _, err := buildAdapterRegistry(c); err == nil {
				t.Fatal("unknown binding accepted")
			}
		})
	}
}

func TestRegistryDriftPreventsProviderIO(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	c := defaults()
	c.Providers = nativeEndpoints(t, srv.URL)
	reg, err := buildAdapterRegistry(c)
	must(t, err)
	c.WorkerAdapter = "foreign"
	for _, r := range []*adapterRegistry{nil, reg} {
		c.adapters = r
		if _, err := checkRoutes(t.Context(), c); !errors.Is(err, adapter.ErrUnsupportedBindings) {
			t.Errorf("unexpected route error: %v", err)
		}
		if _, err := newRelay(t.Context(), c, &Run{ModelPolicy: "test"}, &Attempt{Kind: "worker"}); !errors.Is(err, adapter.ErrUnsupportedBindings) {
			t.Errorf("unexpected relay error: %v", err)
		}
		if _, err := askController(t.Context(), c, questionPrompt{Policy: "test"}); err == nil {
			t.Fatal("question bypassed registry")
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("%d gateway calls with invalid bindings", calls.Load())
	}
}
