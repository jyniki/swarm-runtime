package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

type inferenceReceipt struct {
	studioService
	draftReceipt
}

var checkRequestID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

const studioGenerationTimeout = 12 * time.Second

func inferenceAction(action string) bool { return one(action, "test-controller", "test-worker") }

type draftReceipt struct {
	ClientRequestID string `json:"client_request_id"`
	Protocol        string `json:"protocol"`
	modelCheckRow
}

func draftInference(parent context.Context, args []string) (draftReceipt, error) {
	if len(args) != 5 || args[4] != "--confirm" || !checkRequestID.MatchString(args[3]) || !one(args[0], "controller", "worker") {
		return draftReceipt{}, errProviders
	}
	role, endpoint, model := args[0], args[1], args[2]
	key, problem := providerKey(role)
	if problem != "" || routing.ValidateEndpoint(endpoint) != nil || !adapter.ValidModel(model) || privateModelPart.MatchString(model) || strings.Contains(model, key) {
		return draftReceipt{}, errProviders
	}
	ctx, cancel := context.WithTimeout(parent, studioGenerationTimeout)
	defer cancel()
	var ep adapter.Endpoints
	if role == "controller" {
		ep.Controller, ep.ControllerModel = endpoint, model
	} else {
		ep.Worker, ep.WorkerModel = endpoint, model
	}
	provider := nativeProviderAdapter{endpoints: ep}
	return draftReceipt{args[3], Protocol, provider.inferOnce(ctx, role, args[3])}, nil
}

func (provider nativeProviderAdapter) checkInference(ctx context.Context, role, requestID string) (modelCheckRow, error) {
	if !checkRequestID.MatchString(requestID) || !validStudioProviders(provider.endpoints) || !one(role, "controller", "worker") {
		return modelCheckRow{}, errProviders
	}
	if _, _, err := provider.Probe(ctx); err != nil {
		return modelCheckRow{}, errProviders
	}
	return provider.inferOnce(ctx, role, requestID), nil
}

func (provider nativeProviderAdapter) inferOnce(ctx context.Context, role, requestID string) modelCheckRow {
	_, model, _ := provider.binding(role)
	const prompt = "Reply with exactly OK."

	payload := map[string]json.RawMessage{"stream": jsonBytes(false)}
	if role == "controller" {
		payload["input"], payload["store"], payload["max_output_tokens"] = jsonBytes(prompt), jsonBytes(false), jsonBytes(64)
	} else {
		payload["messages"] = jsonBytes([]object{{"role": "user", "content": prompt}})
		payload["max_tokens"] = jsonBytes(64)
	}
	assessment := routing.Assess(routing.Work{Goal: prompt})
	row := modelCheckRow{role, model, "unknown"}
	decision := adapter.Decision{Target: assessment.Target, Reason: assessment.Reason}
	resp, _, err := provider.postGeneration(ctx, role, "application/json", payload, decision, requestID)
	if err == nil {
		defer resp.Body.Close()
		row.Status = inferenceStatus(resp, role, model)
	}
	if ctx.Err() == context.DeadlineExceeded {
		row.Status = "timeout"
	}
	return row
}

func inferenceStatus(resp *http.Response, role, model string) string {
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusPaymentRequired, http.StatusUnprocessableEntity:
		if failure := rejectedFailure(resp.StatusCode, resp.Body, "", ""); inferenceLimit(failure) {
			return failure
		}
		if resp.StatusCode == http.StatusPaymentRequired {
			return "unknown"
		}
		return "rejected"
	}
	if status := modelCheckFailure(resp); status != "" {
		return status
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var result struct {
		Model, Status string
		Error         *gatewayError
		Output        []struct {
			Type, Role string
			Content    []struct{ Type, Text string }
		}
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct{ Role, Content string }
		}
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &result) != nil {
		return "unknown"
	}
	if result.Error != nil {
		if failure := result.Error.failure(); inferenceLimit(failure) {
			return failure
		}
		return "unknown"
	}
	if result.Model == "" {
		return "unknown"
	}
	if !sameModel(model, result.Model) {
		return "model_mismatch"
	}
	if role == "controller" {
		if result.Status != "completed" || len(result.Choices) != 0 {
			return "unknown"
		}
		found := false
		for _, item := range result.Output {
			if item.Type == "reasoning" {
				continue
			}
			if found || item.Type != "message" || item.Role != "assistant" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || strings.TrimSpace(item.Content[0].Text) != "OK" {
				return "unknown"
			}
			found = true
		}
		if found {
			return "generated"
		}
	} else if len(result.Output) == 0 && len(result.Choices) == 1 {
		choice := result.Choices[0]
		if choice.Finish == "stop" && choice.Message.Role == "assistant" && strings.TrimSpace(choice.Message.Content) == "OK" {
			return "generated"
		}
	}
	return "unknown"
}

func inferenceLimit(failure string) bool {
	return one(failure, "quota_exhausted", "rate_limited", "limit_unspecified")
}
