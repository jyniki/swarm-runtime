package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
	"github.com/jyniki/swarm-runtime/internal/workers"
)

func TestJcodeDiagnosticRemoteFailure(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	bin := t.TempDir()
	c.Providers = idleProviders(t)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SWARM_JCODE_MODE", "independent")
	m, err := checkRoutes(ctx, c)
	must(t, err)
	_, err = g(ctx, repo, "remote", "add", "origin", "https://example.invalid/demo")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(bin, "jcode"), []byte(`#!/bin/sh
cat <<'END'
{"type":"tool_start","name":"private-mark"}
{"type":"tool_exec","name":"private-mark"}
{"type":"tool_done","error":null}
{"type":"tool_done","error":"private-mark","output":"private-mark"}
{"type":"error","message":"private-mark"}
{"type":"done","text":"private-mark","session_id":"private-mark"}
private-mark
END
echo private-mark >&2
exit 1
`), 0700))
	job := dispatch{Protocol: Protocol, Version: Version, Instance: uid(), CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: uid(), Run: uid(), Project: "sample", Origin: origin(ctx, repo), Base: base, Task: task("read", "jcode"), Timeout: 15, ModelPolicy: m.Fingerprint}
	raw := jsonBytes(job)
	out, err := node(ctx, c, raw, false)
	must(t, err)
	d := out.Result.JcodeDiagnostic
	if d == nil || !d.Valid() || d.Stage != "exit" || d.ExitCode != 1 || d.ToolStarts != 1 || d.ToolCalls != 1 || d.ToolResults != 2 || d.ToolErrors != 1 || d.ErrorEvents != 1 || d.DoneEvents != 1 || d.InvalidEvents != 1 || out.Result.Passed || !strings.HasPrefix(out.Error, "jcode: exit status 1") {
		t.Fatalf("missing diagnostic: %+v %s", d, out.Error)
	}
	replay, err := node(ctx, c, raw, true)
	must(t, err)
	if !bytes.Equal(jsonBytes(replay), jsonBytes(out)) || bytes.Contains(jsonBytes(replay), []byte("private-mark")) {
		t.Fatal("receipt drift or leaked Jcode content")
	}
	// Exercise the real coordinator decoder via a local receipt-only transport.
	script := filepath.Join(bin, "ssh")
	mock := func(r receipt) {
		must(t, os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\ncat <<'END'\n"+string(jsonBytes(r))+"\nEND\n"), 0700))
	}
	mock(replay)
	got, err := sshCall(ctx, Node{}, "node-receipt", raw)
	if err == nil || err.Error() != out.Error || got.JcodeDiagnostic == nil || *got.JcodeDiagnostic != *d {
		t.Fatal("coordinator lost failure detail")
	}
	replay.Result.JcodeDiagnostic.Stage = "private-mark"
	mock(replay)
	if _, err = sshCall(ctx, Node{}, "node-receipt", raw); !errors.Is(err, recovery.ErrUnknown) {
		t.Fatal("foreign diagnostic accepted")
	}
	if (&Run{}).goalRetryable(&Attempt{Node: "peer", Kind: "worker", Result: got, Error: out.Error}) {
		t.Fatal("retried remote failure")
	}
	replay.Error = ""
	replay.Result = Result{Engine: "git", Passed: true, JcodeWriteCalls: 1}
	mock(replay)
	if _, err = sshCall(ctx, Node{}, "node-receipt", raw); !errors.Is(err, recovery.ErrUnknown) {
		t.Fatal("read-only task reported a write")
	}
	job.Task.Write = []string{"one.py"}
	raw = jsonBytes(job)
	replay.Fingerprint = digest(raw)
	mock(replay)
	got, err = sshCall(ctx, Node{}, "node-receipt", raw)
	must(t, err)
	if got.JcodeWriteCalls != 1 {
		t.Fatal("remote write receipt lost")
	}
	replay.Result.JcodeWriteCalls = -1
	mock(replay)
	if _, err = sshCall(ctx, Node{}, "node-receipt", raw); !errors.Is(err, recovery.ErrUnknown) {
		t.Fatal("negative count accepted")
	}
}

func TestJcodeDiagnosticProcess(t *testing.T) {
	for _, managed := range []bool{false, true} {
		ctx := t.Context()
		if managed {
			ctx = context.WithValue(ctx, managedJob{}, true)
		}
		unlaunchable := filepath.Join(t.TempDir(), "no-interpreter")
		must(t, os.WriteFile(unlaunchable, []byte("#!/no/such/swarm/interpreter\n"), 0700))
		_, err := execute(ctx, t.TempDir(), baseEnv(), nil, unlaunchable)
		var diagnostic workers.JcodeDiagnostic
		diagnostic.Observe(nil, err)
		if diagnostic.Stage != "process" {
			t.Fatalf("start failure reported as child exit: %+v", diagnostic)
		}
		for _, tc := range []struct {
			cmd, stage   string
			exit, signal int
		}{{"exit 1", "exit", 1, 0}, {"kill -TERM $$", "signal", 0, 15}, {"sleep 5", "timeout", 0, 0}} {
			duration := 5 * time.Second
			if tc.stage == "timeout" {
				duration = 100 * time.Millisecond
			}
			sub, cancel := context.WithTimeout(ctx, duration)
			b, e := execute(sub, t.TempDir(), baseEnv(), nil, "sh", "-c", tc.cmd)
			cancel()
			var d workers.JcodeDiagnostic
			d.Observe(b, e)
			if !d.Valid() || d.Stage != tc.stage || d.Signal != tc.signal || d.ExitCode != tc.exit {
				t.Fatalf("managed=%v cmd=%s err=%v: %+v", managed, tc.cmd, e, d)
			}
		}
	}
	var d workers.JcodeDiagnostic
	d.Observe(nil, errors.New("private-mark"))
	if d.Stage != "process" {
		t.Fatal(d)
	}
	d.Stage = "private-mark"
	if d.Valid() {
		t.Fatal("unknown stage allowed")
	}
}
