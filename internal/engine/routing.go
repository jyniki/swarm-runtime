package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func assessWorker(t Task, revision int) routing.Assessment {
	return routing.Assess(routing.Work{Goal: t.Goal, Acceptance: t.Acceptance, Writes: len(t.Write), Dependencies: len(t.Depends), Revision: revision, Candidate: t.Candidate != ""})
}

func assessAttempt(r *Run, a *Attempt, kind string) routing.Assessment {
	if kind == "worker" {
		return assessWorker(r.task(a.Task), r.Revision)
	}
	w := routing.Work{Goal: r.Request.Goal, Acceptance: r.Request.Acceptance, Checks: len(r.Request.Checks) > 0, Revision: r.Revision}
	for _, t := range r.Tasks {
		w.Writes += len(t.Write)
		w.Dependencies += len(t.Depends)
		w.Candidate = w.Candidate || t.Candidate != ""
	}
	return routing.Assess(w)
}

func needsModels(q Request) bool {
	if q.Commander != "manual" {
		return true
	}
	for _, t := range q.Tasks {
		if one(t.Action, "", "jcode") {
			return true
		}
	}
	return false
}

func completeEndpoints(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !one(key, "controller", "worker", "controller_model", "worker_model", "controller_protocol", "worker_protocol", "controller_key", "worker_key") || seen[key] {
			return false
		}
		value, err := dec.Token()
		if _, ok := value.(string); !ok || err != nil {
			return false
		}
		seen[key] = true
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || len(seen) < 6 || len(seen) > 8 || seen["controller_key"] != seen["worker_key"] {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

var errProviders = errors.New("native providers unavailable")

type routeProbe = adapter.Probe

func checkRoutes(ctx context.Context, c Config) (routing.Status, error) {
	status, _, err := probeRoutes(ctx, c)
	return status, err
}
func probeRoutes(ctx context.Context, c Config) (routing.Status, []routeProbe, error) {
	reg, err := c.registry()
	if err != nil {
		return routing.InitialStatus(c.Providers), nil, err
	}
	return reg.provider.Probe(ctx)
}
func providerKey(stage string) (key, problem string) {
	return readProviderKey("SWARM_" + strings.ToUpper(stage) + "_KEY")
}
func readProviderKey(source string) (key, problem string) {
	return validateProviderKey(os.Getenv(source))
}

func validateProviderKey(key string) (string, string) {
	if key == "" {
		return "", "missing_key"
	}
	if len(key) > 16384 || strings.IndexFunc(key, func(c rune) bool { return c < 33 || c > 126 }) >= 0 {
		return "", "invalid_key"
	}
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "eyj") || one(lower, "dummy", "placeholder", "unused", "none", "not-needed", "empty", "local", "gateway") || len(strings.FieldsFunc(key, func(c rune) bool { return c == '.' })) >= 3 {
		return "", "invalid_key"
	}
	return key, ""
}

func (m nativeProviderAdapter) Probe(ctx context.Context) (routing.Status, []routeProbe, error) {
	status := routing.InitialStatus(m.endpoints)
	if m.endpoints != (adapter.Endpoints{}) && !m.endpoints.ModelsConfigured() {
		return routing.InitialStatus(adapter.Endpoints{}), nil, errProviders
	}
	var checks []routeProbe
	var failures []string
	for _, item := range []struct{ stage, endpoint, protocol string }{{"controller", m.endpoints.Controller, m.endpoints.ControllerProtocol}, {"worker", m.endpoints.Worker, m.endpoints.WorkerProtocol}} {
		start := time.Now()
		code := "ok"
		switch {
		case item.endpoint == "":
			code = "missing_endpoint"
		case !routing.ValidEndpoint(item.endpoint, item.protocol):
			code = "invalid_endpoint"
		default:
			if _, problem := m.key(item.stage); problem != "" {
				code = problem
			}
		}
		detail := code
		if code == "key_source_mismatch" {
			code = "invalid_key"
			detail = "invalid_key: official key source does not match the endpoint and model"
		}
		checks = append(checks, routeProbe{Stage: item.stage, Code: code, Millis: time.Since(start).Milliseconds()})
		if code != "ok" {
			failures = append(failures, item.stage+": "+detail)
			continue
		}
		switch item.stage {
		case "controller":
			status.Controller.Status = "configured"
		case "worker":
			status.Worker.Status = "configured"
		}
	}
	if err := ctx.Err(); err != nil {
		return status, checks, err
	}
	if len(failures) > 0 {
		return status, checks, fmt.Errorf("%w: %s", errProviders, strings.Join(failures, ", "))
	}
	status.Fingerprint = digest(jsonBytes(struct {
		Status    routing.Status
		Endpoints adapter.Endpoints
	}{status, m.endpoints.Public()}))
	return status, checks, nil
}

func writeCatalog(path, modelName string) error {
	var levels []object
	for _, level := range []string{"low", "medium", "high", "xhigh"} {
		levels = append(levels, object{"effort": level, "description": level})
	}
	model := object{"slug": modelName, "display_name": "Swarm Controller", "description": "Swarm controller", "default_reasoning_level": "medium", "supported_reasoning_levels": levels, "shell_type": "shell_command", "visibility": "list", "supported_in_api": true, "priority": 1, "base_instructions": "Follow the supplied task instructions.", "supports_reasoning_summaries": false, "support_verbosity": false, "truncation_policy": object{"mode": "tokens", "limit": 10000}, "supports_parallel_tool_calls": false, "experimental_supported_tools": []string{}, "input_modalities": []string{"text"}}
	return atomicFile(path, jsonBytes(object{"models": []object{model}}))
}
