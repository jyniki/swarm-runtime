package engine

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"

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
	endpoint  string
}

type workerSession struct {
	runID, poolTools string
	relay            *Relay
	trace            *SharedTrace
	diagnostic       *workers.JcodeDiagnostic
}

type codexCommanderAdapter struct{}
type jcodeWorkerAdapter struct{ workerSession }
type magpieProviderAdapter struct{ endpoint string }

func (codexCommanderAdapter) Name() string { return adapter.Codex }
func (jcodeWorkerAdapter) Name() string    { return adapter.Jcode }
func (magpieProviderAdapter) Name() string { return adapter.Magpie }

func (m magpieProviderAdapter) config() Config {
	return Config{Magpie: m.endpoint, ControllerGroup: routing.ControllerGroup, WorkerGroup: routing.WorkerGroup}
}

func (m magpieProviderAdapter) Generate(ctx context.Context, req adapter.ProviderRequest) (*http.Response, error) {
	var path string
	switch req.Group {
	case routing.ControllerGroup:
		path = "/responses"
	case routing.WorkerGroup:
		path = "/chat/completions"
	default:
		return nil, errors.New("unknown model group")
	}
	if req.Session == "" {
		return nil, errors.New("missing turn identity")
	}
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(m.endpoint, "/")+path, bytes.NewReader(req.Payload))
	if err != nil {
		return nil, err
	}
	up.Header.Set("Content-Type", "application/json")
	up.Header.Set("User-Agent", "swarm/"+req.Session)
	up.Header.Set("X-Session-Id", req.Session)
	up.Header.Set("Accept", req.Accept)
	if err := gatewayDispatchAllowed(); err != nil {
		return nil, err
	}
	authorizeMagpie(up)
	return magpieHTTP.Do(up)
}

func buildAdapterRegistry(c Config) (*adapterRegistry, error) {
	if err := c.bindings().Validate(); err != nil {
		return nil, err
	}
	if err := routing.ValidateGateway(c.Magpie, c.ControllerGroup, c.WorkerGroup); err != nil {
		return nil, err
	}
	return &adapterRegistry{commander: codexCommanderAdapter{}, worker: func(s workerSession) adapter.Worker { return jcodeWorkerAdapter{s} }, provider: magpieProviderAdapter{c.Magpie}, endpoint: c.Magpie}, nil
}

func (c Config) registry() (*adapterRegistry, error) {
	if c.adapters == nil {
		return buildAdapterRegistry(c)
	}
	if c.bindings().Validate() != nil || c.adapters.endpoint != c.Magpie || c.ControllerGroup != routing.ControllerGroup || c.WorkerGroup != routing.WorkerGroup {
		return nil, adapter.ErrUnsupportedBindings
	}
	return c.adapters, nil
}
