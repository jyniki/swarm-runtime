package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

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

func magpieRead(ctx context.Context, c Config, args ...string) ([]byte, error) {
	u, err := url.Parse(c.Magpie)
	if err != nil {
		return nil, err
	}
	env := append(baseEnv(), "NO_COLOR=1", "MAGPIE_ADDR="+u.Host)
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		env = append(env, "XDG_CONFIG_HOME="+v)
	}
	return execute(context.WithValue(ctx, adminCommand{}, true), home(), env, nil, append([]string{"magpie"}, args...)...)
}

func authorizeMagpie(q *http.Request) {
	if key := os.Getenv("SWARM_MAGPIE_KEY"); key != "" {
		q.Header.Set("Authorization", "Bearer "+key)
	}
}

var magpieHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Diagnostics are not policy inputs. Never include command output, URLs or
// variable probe timings in the policy fingerprint shared by both nodes.
type routeProbe = adapter.Probe

func probeCode(err error, fallback string) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return fallback
	}
}

func routeModels(ctx context.Context, c Config) (map[string][]string, string) {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(c.Magpie, "/")+"/models", nil)
	if err != nil {
		return nil, "invalid_endpoint"
	}
	authorizeMagpie(req)
	res, err := magpieHTTP.Do(req)
	if err != nil {
		return nil, probeCode(err, "unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Sprintf("http_%d", res.StatusCode)
	}
	var catalog struct {
		Data []struct {
			ID     string
			Levels []string `json:"reasoning_levels"`
		}
	}
	const limit = 16 << 20
	buf, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, probeCode(err, "read_failed")
	}
	if len(buf) > limit || json.Unmarshal(buf, &catalog) != nil || catalog.Data == nil {
		return nil, "invalid_catalog"
	}
	models := map[string][]string{}
	for _, m := range catalog.Data {
		if !one(m.ID, routing.ControllerModel, routing.WorkerModel, routing.WorkerGroup, routing.ControllerGroup) {
			continue
		}
		if _, ok := models[m.ID]; ok {
			return nil, "duplicate_entry"
		}
		slices.Sort(m.Levels)
		for i, level := range m.Levels {
			if level == "" || strings.TrimSpace(level) != level || (i > 0 && m.Levels[i-1] == level) {
				return nil, "invalid_levels"
			}
		}
		models[m.ID] = m.Levels
	}
	return models, "ok"
}

func checkRoutes(ctx context.Context, c Config) (routing.Status, error) {
	if err := gatewayDispatchAllowed(); err != nil {
		return routing.InitialStatus(), err
	}
	status, _, err := probeRoutes(ctx, c)
	if err == nil {
		err = gatewayDispatchAllowed()
	}
	return status, err
}

func probeRoutes(ctx context.Context, c Config) (routing.Status, []routeProbe, error) {
	registry, err := c.registry()
	if err != nil {
		return routing.InitialStatus(), nil, err
	}
	return registry.provider.Probe(ctx)
}

func (m magpieProviderAdapter) Probe(ctx context.Context) (routing.Status, []routeProbe, error) {
	c := m.config()
	status := routing.InitialStatus()
	if err := routing.ValidateGateway(c.Magpie, c.ControllerGroup, c.WorkerGroup); err != nil {
		return status, nil, err
	}
	sub, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	start := time.Now()
	models, code := routeModels(sub, c)
	checks := []routeProbe{{Stage: "catalog", Code: code, Millis: time.Since(start).Milliseconds()}}
	if code != "ok" {
		return status, checks, fmt.Errorf("Magpie catalog: %s", code)
	}
	// Independent read-only commands share one deadline. A slow provider
	// inspection must not consume the worker group's entire time allowance.
	checks = append(checks, routeProbe{Stage: "version"}, routeProbe{Stage: "classifier"}, routeProbe{Stage: "controller_errors"})
	providers := []string{"openai", "deepseek", "jevgo"}
	fallbackStart := len(checks)
	for _, provider := range providers {
		checks = append(checks, routeProbe{Stage: "fallback/" + provider})
	}
	groupStart := len(checks)
	checks = append(checks, routeProbe{Stage: routing.ControllerGroup}, routeProbe{Stage: routing.WorkerGroup})
	var wg sync.WaitGroup
	read := func(i int, validate func(string) string, args ...string) {
		wg.Go(func() {
			started := time.Now()
			raw, err := magpieRead(sub, c, args...)
			if err != nil {
				checks[i].Code = probeCode(err, "cli_failed")
			} else {
				checks[i].Code = validate(string(raw))
			}
			checks[i].Millis = time.Since(started).Milliseconds()
		})
	}
	read(1, func(v string) string {
		if !strings.HasPrefix(v, "magpie ") || len(strings.Fields(v)) < 2 {
			return "invalid_version"
		}
		status.Version = trim(v, 100)
		return "ok"
	}, "--version")
	read(2, func(v string) string {
		status.JevConfigured = routing.ClassifierListed(v)
		if !status.JevConfigured {
			return "classifier_missing"
		}
		return "ok"
	}, "provider", "jevgo")
	provider, _, _ := strings.Cut(routing.ControllerModel, "/")
	read(3, func(v string) string {
		if !routing.PassesErrors(v) {
			return "controller_errors_unverified"
		}
		return "ok"
	}, "provider", provider)
	for i, id := range providers {
		read(fallbackStart+i, func(v string) string {
			if !routing.NoFallback(id, v) {
				return "fallback_unverified"
			}
			return "ok"
		}, "provider", "fallback", id)
	}
	bindings := []*routing.Binding{&status.Controller, &status.Worker}
	for i, b := range bindings {
		levels, ok := models[b.Group]
		b.Levels = models[b.Model]
		switch {
		case !ok:
			checks[groupStart+i].Code = "missing_group"
		case len(b.Levels) == 0:
			checks[groupStart+i].Code = "missing_model_levels"
		case !slices.Equal(levels, b.Levels):
			checks[groupStart+i].Code = "inconsistent_levels"
		default:
			read(groupStart+i, func(v string) string {
				if !routing.Conforms(v, *b) {
					return "binding_mismatch"
				}
				return "ok"
			}, "group", strings.TrimPrefix(b.Group, "group/"))
		}
	}
	wg.Wait()
	for i, b := range bindings {
		b.Status = checks[groupStart+i].Code
		if b.Status == "ok" {
			b.Status = "configured"
		}
	}
	var defects []string
	for _, check := range checks {
		if check.Code != "ok" {
			defects = append(defects, check.Stage+": "+check.Code)
		}
	}
	if len(defects) > 0 {
		return status, checks, fmt.Errorf("Magpie configuration blocked: %s", strings.Join(defects, "; "))
	}
	if err := sub.Err(); err != nil {
		return status, checks, err
	}
	status.Fingerprint = digest(jsonBytes(struct {
		routing.Status
		ControllerErrors string   `json:"controller_errors"`
		NoFallback       []string `json:"no_fallback"`
	}{status, "pass", providers}))
	return status, checks, nil
}

func writeCatalog(ctx context.Context, c Config, relay, path string) error {
	// Codex needs a model catalog to expose the isolated group with the same
	// reasoning choices as its upstream model. Generate it from the pinned model
	// metadata without consulting the user's global Codex files.
	b, err := magpieRead(ctx, c, "agent", "config", "codex", "--gateway", strings.TrimSuffix(relay, "/v1"),
		"--key-env", "SWARM_PROXY", "--model", c.ControllerGroup, "--json")
	if err != nil {
		return err
	}
	var cfg struct {
		Files []struct {
			Path, Content string
		} `json:"files"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		return errors.New("invalid Magpie Codex catalog")
	}
	for _, f := range cfg.Files {
		if strings.HasSuffix(f.Path, "magpie-models.json") {
			var catalog struct{ Models []json.RawMessage }
			if json.Unmarshal([]byte(f.Content), &catalog) != nil {
				return errors.New("invalid Magpie model list")
			}
			for _, item := range catalog.Models {
				var model struct {
					Slug    string
					Default string `json:"default_reasoning_level"`
				}
				if json.Unmarshal(item, &model) == nil && model.Slug == c.ControllerGroup && !one(observedEffort(model.Default), "unknown", "none") {
					return atomicFile(path, jsonBytes(map[string]any{"models": []json.RawMessage{item}}))
				}
			}
		}
	}
	return errors.New("Magpie Codex catalog missing")
}
