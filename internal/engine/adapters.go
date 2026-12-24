package engine

import (
	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/internal/workers"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func (c Config) bindings() adapter.Bindings {
	return adapter.Bindings{Commander: c.CommanderAdapter, Worker: c.WorkerAdapter, Provider: c.ProviderProfile}
}

type adapterRegistry struct {
	commander adapter.Commander
	worker    func(workerSession) adapter.Worker
	provider  adapter.Provider
	endpoints adapter.Endpoints
}

type workerSession struct {
	runID, poolTools string
	relay            *Relay
	trace            *SharedTrace
	diagnostic       *workers.JcodeDiagnostic
}

type codexCommanderAdapter struct{}
type jcodeWorkerAdapter struct{ workerSession }
type nativeProviderAdapter struct{ endpoints adapter.Endpoints }

func (codexCommanderAdapter) Name() string { return adapter.Codex }
func (jcodeWorkerAdapter) Name() string    { return adapter.Jcode }
func (nativeProviderAdapter) Name() string { return adapter.Native }

func buildAdapterRegistry(c Config) (*adapterRegistry, error) {
	if err := c.bindings().Validate(); err != nil {
		return nil, err
	}
	if c.ControllerGroup != routing.ControllerGroup || c.WorkerGroup != routing.WorkerGroup {
		return nil, adapter.ErrUnsupportedBindings
	}
	return &adapterRegistry{commander: codexCommanderAdapter{}, worker: func(s workerSession) adapter.Worker { return jcodeWorkerAdapter{s} }, provider: nativeProviderAdapter{c.Providers}, endpoints: c.Providers}, nil
}

func (c Config) registry() (*adapterRegistry, error) {
	if c.adapters == nil {
		return buildAdapterRegistry(c)
	}
	if c.bindings().Validate() != nil || c.adapters.endpoints != c.Providers || c.ControllerGroup != routing.ControllerGroup || c.WorkerGroup != routing.WorkerGroup {
		return nil, adapter.ErrUnsupportedBindings
	}
	return c.adapters, nil
}
