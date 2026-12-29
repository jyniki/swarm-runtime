package engine

import (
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
	sources   providerSources
}

type workerSession struct {
	runID, poolTools, model, protocol string
	relay                             *Relay
	trace                             *SharedTrace
	diagnostic                        *workers.JcodeDiagnostic
}

type codexCommanderAdapter struct{}
type jcodeWorkerAdapter struct{ workerSession }
type nativeProviderAdapter struct {
	endpoints adapter.Endpoints
	sources   providerSources
}

func (codexCommanderAdapter) Name() string { return adapter.Codex }
func (jcodeWorkerAdapter) Name() string    { return adapter.Jcode }
func (nativeProviderAdapter) Name() string { return adapter.Native }

func buildAdapterRegistry(c Config) (*adapterRegistry, error) {
	if err := c.bindings().Validate(); err != nil {
		return nil, err
	}
	return &adapterRegistry{
		commander: codexCommanderAdapter{},
		worker:    func(s workerSession) adapter.Worker { return jcodeWorkerAdapter{s} },
		provider:  nativeProviderAdapter{endpoints: c.Providers, sources: c.keySources},
		endpoints: c.Providers, sources: c.keySources,
	}, nil
}

func (c Config) registry() (*adapterRegistry, error) {
	if c.adapters == nil {
		return buildAdapterRegistry(c)
	}
	if c.bindings().Validate() != nil || c.adapters.endpoints != c.Providers || c.adapters.sources != c.keySources {
		return nil, adapter.ErrUnsupportedBindings
	}
	return c.adapters, nil
}
