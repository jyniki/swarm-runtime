package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgentStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("SWARM_WORKER_KEY", "do-not-forward")
	t.Setenv("SWARM_HOME", filepath.Join(dir, "unused"))
	write := func(name, script string) {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n[ -z \"$SWARM_WORKER_KEY$SWARM_HOME\" ] && [ \"$PWD\" = / ] || exit 9\n"+script), 0700))
	}
	check := func(codex, jcode string) {
		t.Helper()
		report := agentStatus(t.Context())
		if report.Codex != codex || report.Jcode != jcode || strings.Contains(string(jsonBytes(report)), "private") {
			t.Fatalf("unexpected status: %s", jsonBytes(report))
		}
	}
	check("missing", "missing")
	write("codex", `[ "$*" = 'login status' ] || exit 9
echo 'Logged in using an API key - private' >&2`)
	write("jcode", `[ "$*" = 'auth status --json' ] || exit 9
echo '{"any_available":true,"providers":[{"id":"deepseek","status":"configured","method":"private"}]}'`)
	check("logged_in", "configured")
	write("jcode", `echo '{"any_available":true,"providers":[{"id":"deepseek","status":"available","method":"private"}]}'`)
	check("logged_in", "configured")
	write("jcode", `echo '{"any_available":false,"providers":[{"id":"deepseek","status":"available"}]}'`)
	check("logged_in", "unknown")
	write("codex", `echo 'Not logged in' >&2; exit 1`)
	write("jcode", `echo '{"any_available":true,"providers":[{"id":"openai","status":"configured"},{"id":"deepseek","status":"not_configured"}]}'`)
	check("not_logged_in", "not_configured")
	write("codex", `echo 'Logged in using an API key - private'; exit 1`)
	write("jcode", `echo '{"any_available":true,"providers":[{"id":"deepseek","status":"configured"},{"id":"deepseek","status":"not_configured"}]}'`)
	check("unknown", "unknown")
	write("codex", `echo 'Logged in using an API key - private'; /usr/bin/yes x | /usr/bin/head -c 300000`)
	write("jcode", `echo private`)
	check("unknown", "unknown")
	write("codex", `exec /bin/sleep 30`)
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	if agentStatus(ctx).Codex != "unknown" || time.Since(start) > 3*time.Second {
		t.Fatal("probe ignored cancellation")
	}
	if _, err := os.Stat(home()); !os.IsNotExist(err) {
		t.Fatal("status created an instance")
	}
}
