package engine

import (
	"context"
	"errors"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

type commanderAdapter interface {
	Name() string
	Execute(context.Context, Config, *Run, *Attempt) (Result, error)
}

type workerAdapter interface {
	Name() string
	Execute(context.Context, Config, *Run, Task, *Attempt) (Result, error)
}

type providerAdapter interface {
	Name() string
	Relay(context.Context, Config, *Run, *Attempt) (*Relay, error)
}

type adapterRegistry struct {
	commander commanderAdapter
	worker    workerAdapter
	provider  providerAdapter
}

type codexCommanderAdapter struct{}

type jcodeWorkerAdapter struct{}

type magpieProviderAdapter struct{}

func (codexCommanderAdapter) Name() string { return adapter.Codex }
func (jcodeWorkerAdapter) Name() string    { return adapter.Jcode }
func (magpieProviderAdapter) Name() string { return adapter.Magpie }

func (codexCommanderAdapter) Execute(ctx context.Context, c Config, r *Run, a *Attempt) (Result, error) {
	return runCommander(ctx, c, r, a)
}

func (jcodeWorkerAdapter) Execute(ctx context.Context, c Config, r *Run, t Task, a *Attempt) (Result, error) {
	return localWorker(ctx, c, r, t, a)
}

func (magpieProviderAdapter) Relay(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	return serveMagpieRelay(ctx, c, r, a)
}

func buildAdapterRegistry(c Config) (*adapterRegistry, error) {
	if c.CommanderAdapter != adapter.Codex || c.WorkerAdapter != adapter.Jcode || c.ProviderProfile != adapter.Magpie {
		return nil, errors.New("unsupported adapter contract; use codex, jcode and magpie explicitly")
	}
	return &adapterRegistry{
		commander: codexCommanderAdapter{},
		worker:    jcodeWorkerAdapter{},
		provider:  magpieProviderAdapter{},
	}, nil
}

func (en *Engine) adapterBindings() map[string]string {
	bindings := map[string]string{
		"commander": en.c.CommanderAdapter,
		"worker":    en.c.WorkerAdapter,
		"provider":  en.c.ProviderProfile,
	}
	if en.c.adapters != nil {
		bindings["commander"] = en.c.adapters.commander.Name()
		bindings["worker"] = en.c.adapters.worker.Name()
		bindings["provider"] = en.c.adapters.provider.Name()
	}
	return bindings
}
