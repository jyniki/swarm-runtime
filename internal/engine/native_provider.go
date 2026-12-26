package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

var nativeHTTP = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func nativePost(ctx context.Context, stage, endpoint, path, accept string, body []byte, checkID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(endpoint, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, errProviders
	}
	key := providerKey(stage)
	if strings.TrimSpace(key) == "" {
		return nil, errProviders
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	if checkID != "" {
		req.Header.Set("X-Client-Request-Id", checkID)
	}
	res, err := nativeHTTP.Do(req)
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
	var payload map[string]json.RawMessage
	var group string
	if req.Session == "" || json.Unmarshal(req.Payload, &payload) != nil || json.Unmarshal(payload["model"], &group) != nil || group != req.Group || !one(group, routing.ControllerGroup, routing.WorkerGroup) {
		return nil, d, errProviders
	}
	endpoint, model := m.endpoints.Worker, m.endpoints.WorkerModel
	if group == routing.ControllerGroup {
		endpoint, model = m.endpoints.Controller, m.endpoints.ControllerModel
	}
	return postGeneration(ctx, group, endpoint, model, req.Accept, payload, d, "")
}

func postGeneration(ctx context.Context, group, endpoint, model, accept string, payload map[string]json.RawMessage, d adapter.Decision, checkID string) (*http.Response, adapter.Decision, error) {
	sent, err := routing.Effort(group, d.Target)
	if err != nil {
		return nil, d, errProviders
	}
	stage, path := "worker", "/chat/completions"
	if group == routing.ControllerGroup {
		stage, path = "controller", "/responses"
		delete(payload, "reasoning_effort")
		reasoning := map[string]json.RawMessage{}
		if raw, ok := payload["reasoning"]; ok && (json.Unmarshal(raw, &reasoning) != nil || reasoning == nil) {
			return nil, d, errProviders
		}
		reasoning["effort"] = jsonBytes(sent)
		payload["reasoning"] = jsonBytes(reasoning)
	} else {
		delete(payload, "reasoning")
		payload["reasoning_effort"] = jsonBytes(sent)
	}
	payload["model"] = jsonBytes(modelID(model))
	res, err := nativePost(ctx, stage, endpoint, path, accept, jsonBytes(payload), checkID)
	if err != nil {
		return nil, d, err
	}
	d.Sent, d.Model = sent, model
	return res, d, nil
}

func (r *Route) recordDecision(d adapter.Decision, res *http.Response, err error) {
	r.Reason = d.Reason
	r.Target, r.Sent, r.Routed = known(d.Target), known(d.Sent), known(d.Model)
	r.Served, r.Effective = "unknown", "unknown"
	if err != nil {
		r.Failure = "gateway unavailable"
		return
	}
	r.Status = res.StatusCode
	r.Request = res.Header.Get("X-Request-Id")
	if res.StatusCode != http.StatusOK {
		r.Failure = rejectedFailure(res.StatusCode, res.Body, r.Model, d.Model)
	}
}
