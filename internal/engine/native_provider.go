package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func (m nativeProviderAdapter) nativePost(ctx context.Context, stage, path, accept string, body []byte, checkID string) (*http.Response, error) {
	endpoint, _, _ := m.binding(stage)
	key, problem := m.key(stage)
	if problem != "" {
		return nil, errProviders
	}
	res, err := modelkit.Post(ctx, endpoint, path, key, accept, body, checkID)
	if err != nil {
		return nil, errProviders
	}
	return res, nil
}

func modelID(model string) string { _, id, _ := strings.Cut(model, "/"); return id }

func (m nativeProviderAdapter) Generate(ctx context.Context, req adapter.ProviderRequest) (*http.Response, adapter.Decision, error) {
	var d adapter.Decision
	if !routing.ValidAssessment(req.Target, req.Reason) {
		return nil, d, errProviders
	}
	d.Target, d.Reason = req.Target, req.Reason
	if _, _, err := m.Probe(ctx); err != nil {
		return nil, d, err
	}
	agent, err := adapter.Executor(req.Agent)
	_, bound, _ := m.binding(agent.Stage)
	var payload map[string]json.RawMessage
	var requested string
	if err != nil || req.Model != bound || req.Session == "" || json.Unmarshal(req.Payload, &payload) != nil || json.Unmarshal(payload["model"], &requested) != nil || requested != bound {
		return nil, d, errProviders
	}
	return m.postGeneration(ctx, agent.Stage, req.Accept, payload, d, "")
}

func (m nativeProviderAdapter) postGeneration(ctx context.Context, stage, accept string, payload map[string]json.RawMessage, d adapter.Decision, checkID string) (*http.Response, adapter.Decision, error) {
	policy := m.endpoints.Policy()
	var binding adapter.RoutingBinding
	switch stage {
	case "controller":
		binding = policy.Controller
	case "worker":
		binding = policy.Worker
	default:
		return nil, d, errProviders
	}
	profile, err := modelkit.Resolve(binding.Model)
	if err != nil {
		return nil, d, errProviders
	}
	wire, err := profile.Encode(binding.Protocol, d.Target, payload)
	if err != nil {
		return nil, d, errProviders
	}
	d.Mapped = wire.Mapped
	res, err := m.nativePost(ctx, stage, wire.Path, accept, wire.Body, checkID)
	if err != nil {
		return nil, d, err
	}
	d.Sent, d.Model = wire.Mapped, binding.Model
	return res, d, nil
}

func (r *Route) recordDecision(d adapter.Decision, res *http.Response, err error) {
	r.Reason = d.Reason
	r.Target, r.Sent, r.Routed = known(d.Target), known(d.Sent), known(d.Model)
	r.Served = "unknown"
	r.Evidence, r.Effective = modelkit.Observation{}.Resolve(known(d.Mapped), r.Sent, 0, nil)
	if err != nil {
		r.Failure = "gateway unavailable"
		return
	}
	r.Status = res.StatusCode
	r.Request = res.Header.Get("X-Request-Id")
	if res.StatusCode != http.StatusOK {
		r.Failure = rejectedFailure(res.StatusCode, res.Body, r.Protocol, d.Model)
		if r.Failure == "effort_unsupported" {
			r.Issue = "unsupported"
			r.Source = "unsupported"
		}
	}
}
