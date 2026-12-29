package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const calibrationTTL = 24 * time.Hour

type calibrationCheck struct {
	Targets []string `json:"targets"`
	Mapped  string   `json:"mapped_effort"`
	Status  string   `json:"status"`
}

type calibrationReport struct {
	Role               string             `json:"role"`
	Model              string             `json:"model"`
	Protocol           string             `json:"protocol"`
	CapabilityID       string             `json:"capability_id"`
	CapabilityRevision string             `json:"capability_revision"`
	EffortParameter    string             `json:"effort_parameter"`
	Scope              string             `json:"scope"`
	Source             string             `json:"source"`
	CheckedAt          *time.Time         `json:"checked_at"`
	Checks             []calibrationCheck `json:"checks"`
}

type calibrationCache struct {
	Binding   string    `json:"binding"`
	CheckedAt time.Time `json:"checked_at"`
	Statuses  []string  `json:"statuses"`
}

func calibrateCLI(ctx context.Context, c Config, args []string) error {
	r, err := calibrate(ctx, c, args)
	if r.Role != "" {
		printJSON(r)
	}
	return err
}

func calibrate(ctx context.Context, c Config, args []string) (calibrationReport, error) {
	var report calibrationReport
	if len(args) < 1 || len(args) > 2 || !one(args[0], "controller", "worker") || len(args) == 2 && args[1] != "--confirm" {
		return report, errors.New("usage: swarmctl calibrate controller|worker [--confirm]")
	}
	role, confirm := args[0], len(args) == 2
	path := filepath.Join(home(), "calibration-"+role+".json")
	if confirm {
		unlock, err := lockFile(ctx, path+".lock")
		if err != nil {
			return report, err
		}
		defer unlock()
		if err := atomicFile(path, nil); err != nil {
			return report, err
		}
	}
	provider := nativeProviderAdapter{endpoints: c.Providers, sources: c.keySources}
	endpoint, model, source := provider.binding(role)
	key, problem := provider.key(role)
	if !validStudioProviders(c.Providers) || privateModelPart.MatchString(model) || key != "" && strings.Contains(model, key) {
		return report, errProviders
	}
	wire := c.Providers.ControllerProtocol
	if role == "worker" {
		wire = c.Providers.WorkerProtocol
	}
	report, err := calibrationPlan(role, endpoint, model, wire)
	if err != nil {
		return report, err
	}
	binding := digest(jsonBytes([]any{Version, Protocol, c.Instance, source, report}))
	if !confirm {
		report.readCache(path, binding)
		return report, nil
	}
	if problem != "" {
		return report, fmt.Errorf("%w: %s", errProviders, problem)
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	entry := calibrationCache{Binding: binding, CheckedAt: time.Now().UTC()}
	report.Source, report.CheckedAt = "probe", &entry.CheckedAt
	var failure error
	for i := range report.Checks {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		check := &report.Checks[i]
		probe, cancel := context.WithTimeout(ctx, studioGenerationTimeout)
		row := provider.inferTarget(probe, role, "", adapter.Decision{Target: check.Targets[0]})
		cancel()
		check.Status = row.Status
		entry.Statuses = append(entry.Statuses, row.Status)
		if row.Status != "generated" {
			failure = fmt.Errorf("calibration stopped at %s: %s", check.Mapped, row.Status)
			break
		}
	}
	return report, errors.Join(failure, atomicFile(path, jsonBytes(entry)))
}

func calibrationPlan(role, endpoint, model, wire string) (calibrationReport, error) {
	profile, err := modelkit.Resolve(model)
	if err != nil {
		return calibrationReport{}, err
	}
	report := calibrationReport{
		Role: role, Model: model, Protocol: wire, Scope: "non_streaming_text", Source: "local",
		CapabilityID: modelkit.CapabilityID(endpoint, model, wire), CapabilityRevision: modelkit.CapabilityRevision,
		EffortParameter: modelkit.EffortParameter(wire),
	}
	indices := map[string]int{}
	for _, target := range modelkit.Targets() {
		mapped, err := profile.Effort(target)
		if err != nil {
			return calibrationReport{}, err
		}
		i, found := indices[mapped]
		if !found {
			i = len(report.Checks)
			indices[mapped] = i
			report.Checks = append(report.Checks, calibrationCheck{Mapped: mapped, Status: "untested"})
		}
		report.Checks[i].Targets = append(report.Checks[i].Targets, target)
	}
	return report, nil
}

func (r *calibrationReport) readCache(path, binding string) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer file.Close()
	const limit = 4096
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	var cached calibrationCache
	if err != nil || len(data) > limit || decode(data, &cached) != nil || !bytes.Equal(data, jsonBytes(cached)) || cached.Binding != binding {
		return
	}
	age := time.Since(cached.CheckedAt)
	n := len(cached.Statuses)
	if age < 0 || age >= calibrationTTL || n == 0 || n > len(r.Checks) {
		return
	}
	for _, status := range cached.Statuses[:n-1] {
		if status != "generated" {
			return
		}
	}
	last := cached.Statuses[n-1]
	complete := last == "generated" && n == len(r.Checks)
	if !complete && !inferenceLimit(last) && !one(last, "unknown", "rejected", "effort_unsupported", "model_mismatch", "timeout", "unauthorized", "forbidden", "unsupported", "redirect") {
		return
	}
	r.Source, r.CheckedAt = "cache", &cached.CheckedAt
	for i, status := range cached.Statuses {
		r.Checks[i].Status = status
	}
}
