package engine

import (
	"context"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestBuildAdapterRegistryUsesExplicitBindings(t *testing.T) {
	c := defaults()
	registry, err := buildAdapterRegistry(c)
	if err != nil {
		t.Fatal(err)
	}
	if registry.commander.Name() != adapter.Codex || registry.worker.Name() != adapter.Jcode || registry.provider.Name() != adapter.Magpie {
		t.Fatalf("unexpected registry bindings: %s/%s/%s", registry.commander.Name(), registry.worker.Name(), registry.provider.Name())
	}
	if _, err := registry.provider.Relay(context.Background(), c, &Run{ModelPolicy: ""}, &Attempt{Kind: "worker"}); err == nil {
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
