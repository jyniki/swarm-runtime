package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/recovery"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestNodeProbeMatchesProjectBaseline(t *testing.T) {
	c, repo := fixture(t)
	ctx := context.Background()
	c.Instance = auth.Instance("probe")
	_, err := g(ctx, repo, "remote", "add", "origin", "https://example.invalid/swarm/probe")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	originHash := origin(ctx, repo)
	q := probeRequest{Protocol: Protocol, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "magpie", Version: Version, Nonce: uid(), Project: "sample", Base: base, Origin: originHash}
	out, err := probeNode(ctx, c, jsonBytes(q))
	must(t, err)
	if out.Error != "" || out.Protocol != Protocol || out.Version != Version || out.Base != base || out.Origin != originHash || out.Engine != "go" || out.Challenge != digest(jsonBytes(q)) {
		t.Fatal(out)
	}
	q.Base = string(make([]byte, 64))
	if _, err = probeNode(ctx, c, jsonBytes(q)); err == nil {
		t.Fatal("invalid baseline accepted")
	}
	q.Base = base
	q.Origin = digest([]byte("other"))
	out, err = probeNode(ctx, c, jsonBytes(q))
	must(t, err)
	if out.Error == "" {
		t.Fatal("origin mismatch accepted")
	}
}
func TestNodeStdioRejectsUnboundInstance(t *testing.T) {
	c, _ := fixture(t)
	c.Instance = auth.Instance("probe")
	job := dispatch{Protocol: Protocol, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "magpie", Version: Version, Instance: auth.Instance("other"), ID: uid(), Run: uid(), Project: "sample"}
	if err := nodeStdio(context.Background(), c, "node-exec", jsonBytes(job)); err == nil {
		t.Fatal("foreign node instance accepted")
	}
}

func TestNodeAdapterContractRefused(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	c.Instance = auth.Instance("probe")
	_, err := g(ctx, repo, "remote", "add", "origin", "https://example.invalid/demo")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	job := dispatch{Protocol: Protocol, Version: Version, Instance: c.Instance, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "magpie", ID: uid(), Run: uid(), Project: "sample", Base: base, Origin: origin(ctx, repo), Task: Task{ID: "read", Goal: "inspect", Action: "noop"}, Timeout: 10, Requests: 1}
	probe := probeRequest{Protocol: Protocol, Version: Version, CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "magpie", Nonce: uid(), Project: job.Project, Base: job.Base, Origin: job.Origin, Action: job.Task.Action}
	report, err := probeNode(ctx, c, jsonBytes(probe))
	must(t, err)
	if report.Error != "" {
		t.Fatal(report.Error)
	}
	out, err := node(ctx, c, jsonBytes(job), false)
	must(t, err)
	if !out.Result.Passed {
		t.Fatal(out.Error)
	}
	job.ID = uid()
	job.WorkerAdapter = "aider"
	probe.WorkerAdapter = job.WorkerAdapter
	if _, err := node(ctx, c, jsonBytes(job), false); err == nil {
		t.Fatal("accepted wrong worker")
	}
	if _, err := os.Stat(filepath.Join(home(), "node-jobs", job.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid dispatch created a job", err)
	}
	if _, err := probeNode(ctx, c, jsonBytes(probe)); err == nil {
		t.Fatal("accepted wrong probe")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	must(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n: > \"${0%/*}/sent\"\nexit 1\n"), 0700))
	for _, op := range []string{"node-exec", "node-receipt"} {
		if _, err := sshCall(ctx, Node{}, op, jsonBytes(job)); !errors.Is(err, adapter.ErrUnsupportedBindings) || !errors.Is(err, recovery.ErrUnknown) {
			t.Errorf("%s: %v", op, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "sent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("SSH invoked on binding drift")
	}
}
