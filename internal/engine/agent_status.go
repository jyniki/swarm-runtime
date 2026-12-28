package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type agentReport struct {
	Protocol string `json:"protocol"`
	Check    string `json:"check"`
	Codex    string `json:"codex"`
	Jcode    string `json:"jcode_deepseek"`
}

func agentStatus(ctx context.Context) agentReport {
	return agentReport{Protocol: Protocol, Check: "agent-status", Codex: agentProbe(ctx, "codex", "login", "status"), Jcode: agentProbe(ctx, "jcode", "auth", "status", "--json")}
}

func agentProbe(parent context.Context, name string, args ...string) string {
	path, err := exec.LookPath(name)
	if errors.Is(err, exec.ErrNotFound) {
		return "missing"
	}
	if err != nil || !filepath.IsAbs(path) {
		return "unknown"
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "USER=" + os.Getenv("USER"), "LANG=en_US.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	out, stderr := &capped{limit: 256 << 10}, &capped{limit: 8192}
	cmd.Stdout, cmd.Stderr = out, stderr
	err = guardedRun(ctx, cmd)
	if ctx.Err() != nil || out.overflow || stderr.overflow || cmd.ProcessState == nil {
		return "unknown"
	}
	if name == "codex" {
		text := strings.TrimSpace(out.String() + "\n" + stderr.String())
		if cmd.ProcessState.ExitCode() == 1 && text == "Not logged in" {
			return "not_logged_in"
		}
		if err == nil && !strings.ContainsAny(text, "\r\n") && (text == "Logged in using ChatGPT" || strings.HasPrefix(text, "Logged in using an API key - ")) {
			return "logged_in"
		}
		return "unknown"
	}
	var report struct {
		AnyAvailable *bool `json:"any_available"`
		Providers    []struct{ ID, Status string }
	}
	if err != nil || json.Unmarshal(out.Bytes(), &report) != nil || report.AnyAvailable == nil {
		return "unknown"
	}
	status := ""
	for _, provider := range report.Providers {
		if provider.ID == "deepseek" {
			if provider.Status == "available" {
				provider.Status = "configured"
			}
			if status != "" || !one(provider.Status, "configured", "not_configured") {
				return "unknown"
			}
			status = provider.Status
		}
	}
	if status == "" || (status == "configured" && !*report.AnyAvailable) {
		return "unknown"
	}
	return status
}
