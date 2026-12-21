package main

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
)

const (
	controllerGroup = "group/swarm-controller"
	workerGroup     = "group/swarm-worker"
	controllerModel = "openai/gpt-6.3-astra"
	workerModel     = "deepseek/deepseek-flash"
	classifier      = "jevgo/jev-latest"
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

// Only externally managed groups may be used. Never create one, modify a
// provider, or resolve a model from the user's personal CLI settings.
func gateway(c Config) error {
	u, e := url.Parse(c.Magpie)
	if e != nil || !one(u.Scheme, "http", "https") || u.User != nil || !one(u.Hostname(), "localhost", "127.0.0.1", "::1") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !one(u.EscapedPath(), "/v1", "/v1/") {
		return errors.New("Magpie must be a loopback /v1 endpoint")
	}
	if c.WorkerGroup != workerGroup || c.ControllerGroup != controllerGroup {
		return errors.New("required Magpie bindings: " + controllerGroup + " and " + workerGroup)
	}
	return nil
}

type binding struct {
	Group  string   `json:"group"`
	Model  string   `json:"expected_model"`
	Levels []string `json:"reasoning_levels"`
	Status string   `json:"status"`
}
type routeStatus struct {
	Version       string  `json:"magpie_cli_version"`
	Classifier    string  `json:"classifier"`
	JevConfigured bool    `json:"classifier_configured"`
	Routing       string  `json:"routing"`
	Stays         string  `json:"stays"`
	Effort        string  `json:"effort"`
	Controller    binding `json:"controller"`
	Worker        binding `json:"worker"`
	Fingerprint   string  `json:"policy_fingerprint,omitempty"`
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

// Magpie currently offers human-readable group inspection. Fail closed on any
// unrecognized routing line, extra member, fixed effort or fallback classifier.
func conforms(text string, b binding) bool {
	fields := map[string]string{"routing": "order", "stays": "turn", "effort": "auto", "classifier": classifier}
	header, model := false, false
	for _, line := range strings.Split(text, "\n") {
		row := strings.Fields(line)
		if len(row) == 0 {
			continue
		}
		if len(row) < 2 {
			return false
		}
		switch row[0] {
		case strings.TrimPrefix(b.Group, "group/"):
			if header || row[1] != b.Group {
				return false
			}
			header = true
		case "models":
			if model || len(row) < 3 || row[1] != "1" || row[2] != b.Model {
				return false
			}
			model = true
		case "used":
			if row[1] != "by" {
				return false
			}
		default:
			if fields[row[0]] != row[1] {
				return false
			}
			delete(fields, row[0])
		}
	}
	return header && model && len(fields) == 0
}

func authorizeMagpie(q *http.Request) {
	if key := os.Getenv("SWARM_MAGPIE_KEY"); key != "" {
		q.Header.Set("Authorization", "Bearer "+key)
	}
}

var magpieHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Diagnostics are not policy inputs. Never include command output, URLs or
// variable probe timings in the policy fingerprint shared by both nodes.
type routeProbe struct {
	Stage  string `json:"stage"`
	Code   string `json:"code"`
	Millis int64  `json:"elapsed_ms"`
}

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
		if !one(m.ID, controllerModel, workerModel, workerGroup, controllerGroup) {
			continue
		}
		if _, ok := models[m.ID]; ok {
			return nil, "duplicate_entry"
		}
		slices.Sort(m.Levels)
		models[m.ID] = m.Levels
	}
	return models, "ok"
}

func checkRoutes(ctx context.Context, c Config) (routeStatus, error) {
	status, _, err := probeRoutes(ctx, c)
	return status, err
}

func probeRoutes(ctx context.Context, c Config) (routeStatus, []routeProbe, error) {
	status := routeStatus{Classifier: classifier, Routing: "order", Stays: "turn", Effort: "auto", Controller: binding{Group: controllerGroup, Model: controllerModel, Status: "unknown"}, Worker: binding{Group: workerGroup, Model: workerModel, Status: "unknown"}}
	if err := gateway(c); err != nil {
		return status, nil, err
	}
	sub, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	start := time.Now()
	models, code := routeModels(sub, c)
	checks := []routeProbe{{"catalog", code, time.Since(start).Milliseconds()}}
	if code != "ok" {
		return status, checks, fmt.Errorf("Magpie catalog: %s", code)
	}
	// Independent read-only commands share one deadline. A slow provider
	// inspection must not consume the worker group's entire time allowance.
	checks = append(checks, routeProbe{Stage: "version"}, routeProbe{Stage: "classifier"}, routeProbe{Stage: controllerGroup}, routeProbe{Stage: workerGroup})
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
		status.JevConfigured = slices.Contains(strings.Fields(v), classifier)
		if !status.JevConfigured {
			return "classifier_missing"
		}
		return "ok"
	}, "provider", "jevgo")
	bindings := []*binding{&status.Controller, &status.Worker}
	for i, b := range bindings {
		levels, ok := models[b.Group]
		b.Levels = models[b.Model]
		switch {
		case !ok:
			checks[i+3].Code = "missing_group"
		case len(b.Levels) == 0:
			checks[i+3].Code = "missing_model_levels"
		case !slices.Equal(levels, b.Levels):
			checks[i+3].Code = "inconsistent_levels"
		default:
			read(i+3, func(v string) string {
				if !conforms(v, *b) {
					return "binding_mismatch"
				}
				return "ok"
			}, "group", strings.TrimPrefix(b.Group, "group/"))
		}
	}
	wg.Wait()
	for i, b := range bindings {
		b.Status = checks[i+3].Code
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
	status.Fingerprint = digest(jsonBytes(status))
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
