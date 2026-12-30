package engine

import (
	"strings"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestNativeKeySelectionIsLocalToOneConfiguration(t *testing.T) {
	t.Setenv("SWARM_CONTROLLER_KEY", "explicit-controller")
	t.Setenv("SWARM_WORKER_KEY", "explicit-worker")
	t.Setenv("OPENAI_API_KEY", "official-controller")
	t.Setenv("DEEPSEEK_API_KEY", "official-worker")
	c := defaults()
	c.Providers.Controller, c.Providers.ControllerModel = "https://api.openai.com/v1", "openai/code"
	c.Providers.Worker, c.Providers.WorkerModel = "https://api.deepseek.com/v1/", "deepseek/work"
	before := string(jsonBytes(c))
	sources, rest, err := parseProviderSources([]string{"--worker-key-env", "DEEPSEEK_API_KEY", "--controller-key-env", "OPENAI_API_KEY", "peer", "8"})
	if err != nil || strings.Join(rest, " ") != "peer 8" {
		t.Fatal("lost coordinator arguments")
	}
	c.keySources = sources
	if string(jsonBytes(c)) != before {
		t.Fatal("selectors persisted")
	}
	reg, err := c.registry()
	must(t, err)
	c.adapters = reg
	for _, role := range []string{"controller", "worker"} {
		selected := reg.provider.(nativeProviderAdapter)
		if value, problem := selected.key(role); value != "official-"+role || problem != "" {
			t.Fatal("wrong selected source", role)
		}
		if value, problem := (nativeProviderAdapter{endpoints: c.Providers}).key(role); value != "explicit-"+role || problem != "" {
			t.Fatal("another instance inherited key choice")
		}
	}
	c.keySources = providerSources{}
	if _, err := c.registry(); err == nil {
		t.Fatal("stale registry accepted")
	}
	for _, kv := range baseEnv() {
		if strings.Contains(kv, "_KEY=") {
			t.Fatal("client inherited key")
		}
	}
}

func TestStudioPreflightHonorsRegistrySources(t *testing.T) {
	ep := idleProviders(t)
	selected := nativeProviderAdapter{endpoints: ep, sources: providerSources{controller: "OPENAI_API_KEY"}}
	if _, err := selected.checkCatalog(t.Context()); err == nil {
		t.Fatal("catalog ignored source mismatch")
	}
	if _, err := selected.checkInference(t.Context(), "worker", "aaaaaaaa-1111-4444-8888-123456789abc"); err == nil {
		t.Fatal("inference ignored source mismatch")
	}
}

func TestProviderFileKeysTakePrecedenceOverEnvironment(t *testing.T) {
	t.Setenv("SWARM_CONTROLLER_KEY", "wrong-controller")
	t.Setenv("SWARM_WORKER_KEY", "wrong-worker")
	c := defaults()
	c.Providers = adapter.Endpoints{
		Controller: "https://controller.example/v1", ControllerModel: "vendor/controller", ControllerProtocol: "responses",
		Worker: "https://worker.example/v1", WorkerModel: "vendor/worker", WorkerProtocol: "chat/completions",
		ControllerKey: "file-controller", WorkerKey: "file-worker",
	}
	provider := nativeProviderAdapter{endpoints: c.Providers}
	if key, problem := provider.key("controller"); key != "file-controller" || problem != "" {
		t.Fatalf("controller key = %q, %q", key, problem)
	}
	if key, problem := provider.key("worker"); key != "file-worker" || problem != "" {
		t.Fatalf("worker key = %q, %q", key, problem)
	}
	if got := c.Providers.Public(); got.ControllerKey != "" || got.WorkerKey != "" {
		t.Fatal("public provider data retained credentials")
	}
}
