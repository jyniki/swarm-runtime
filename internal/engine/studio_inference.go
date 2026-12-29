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
	if len(args) != 6 || args[5] != "--confirm" || !checkRequestID.MatchString(args[4]) || !one(args[0], "controller", "worker") {
		return draftReceipt{}, errProviders
	}
	role, endpoint, model := args[0], args[1], args[2]
	wire := args[3]
	agent := adapter.Codex
	if role == "worker" {
		agent = adapter.Jcode
	}
	key, problem := providerKey(role)
	if problem != "" || !routing.ValidEndpoint(endpoint, wire) || !adapter.ValidBinding(agent, model, wire) || privateModelPart.MatchString(model) || strings.Contains(model, key) {
		return draftReceipt{}, errProviders
	}
	ctx, cancel := context.WithTimeout(parent, studioGenerationTimeout)
	defer cancel()
	var ep adapter.Endpoints
	if role == "controller" {
		ep.Controller, ep.ControllerModel, ep.ControllerProtocol = endpoint, model, wire
	} else {
		ep.Worker, ep.WorkerModel, ep.WorkerProtocol = endpoint, model, wire
	}
	provider := nativeProviderAdapter{endpoints: ep}
	return draftReceipt{args[4], Protocol, provider.inferOnce(ctx, role, args[4])}, nil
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

const inferencePrompt = "Reply with exactly OK."

func inferencePayload(wire string) map[string]json.RawMessage {
	payload := map[string]json.RawMessage{"stream": jsonBytes(false)}
	if wire == "responses" {
		payload["input"], payload["store"], payload["max_output_tokens"] = jsonBytes(inferencePrompt), jsonBytes(false), jsonBytes(64)
	} else {
		payload["messages"] = jsonBytes([]object{{"role": "user", "content": inferencePrompt}})
		payload["max_tokens"] = jsonBytes(64)
	}
	return payload
}

func (provider nativeProviderAdapter) inferOnce(ctx context.Context, role, requestID string) modelCheckRow {
	assessment := routing.Assess(routing.Work{Goal: inferencePrompt})
	return provider.inferTarget(ctx, role, requestID, adapter.Decision{Target: assessment.Target, Reason: assessment.Reason})
}

func (provider nativeProviderAdapter) inferTarget(ctx context.Context, role, requestID string, decision adapter.Decision) modelCheckRow {
	_, model, _ := provider.binding(role)
	wire := provider.endpoints.ControllerProtocol
	if role == "worker" {
		wire = provider.endpoints.WorkerProtocol
	}
	row := modelCheckRow{role, model, "unknown"}
	resp, _, err := provider.postGeneration(ctx, role, "application/json", inferencePayload(wire), decision, requestID)
	if err == nil {
		defer resp.Body.Close()
		row.Status = inferenceStatus(resp, wire, model)
	}
	if ctx.Err() == context.DeadlineExceeded {
		row.Status = "timeout"
	}
	return row
}

func inferenceStatus(resp *http.Response, wire, model string) string {
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusPaymentRequired, http.StatusUnprocessableEntity:
		failure := rejectedFailure(resp.StatusCode, resp.Body, wire, model)
		if failure == "effort_unsupported" || inferenceLimit(failure) {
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
		Model, Status, Type, Role string
		Stop                      string `json:"stop_reason"`
		Content                   []struct{ Type, Text string }
		Error                     *gatewayError
		Output                    []struct {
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
	if wire == "messages" {
		if result.Type != "message" || result.Role != "assistant" || result.Stop != "end_turn" || len(result.Output)+len(result.Choices) != 0 {
			return "unknown"
		}
		content := result.Content
		for len(content) > 0 && content[0].Type == "thinking" {
			content = content[1:]
		}
		if len(content) == 1 && content[0].Type == "text" && strings.TrimSpace(content[0].Text) == "OK" {
			return "generated"
		}
		return "unknown"
	}
	if wire == "responses" {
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
	} else if wire == "chat/completions" && len(result.Output) == 0 && len(result.Choices) == 1 {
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
