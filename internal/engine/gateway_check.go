package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jyniki/swarm-runtime/integrations"
	"github.com/jyniki/swarm-runtime/internal/routing"
)

var gatewayVersion = regexp.MustCompile(`^magpie [0-9]+\.[0-9]+\.[0-9]+$`)

type gatewaySample struct {
	Group           string  `json:"group"`
	Gateway         string  `json:"gateway"`
	Endpoint        string  `json:"endpoint"`
	Model           string  `json:"model"`
	Scenario        string  `json:"scenario"`
	Requested       string  `json:"requested"`
	Sent            string  `json:"sent"`
	Target          *string `json:"target"`
	Failure         *string `json:"failure"`
	Stream          *bool   `json:"stream"`
	Passed          *bool   `json:"passed"`
	HTTP            int     `json:"http"`
	ClassifierCalls int     `json:"classifier_calls"`
	GenerationCalls *int    `json:"generation_calls"`
	Receipts        *int    `json:"classifier_receipts"`
}

type gatewayReport struct {
	Models   string          `json:"models"`
	Passed   *bool           `json:"passed"`
	Failures []string        `json:"failures"`
	Rows     []gatewaySample `json:"offline_routing"`
	Group    string          `json:"group,omitempty"`
	Error    string          `json:"error,omitempty"`
}

var gatewayEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
var gatewayFaults = []string{"classifier_503", "classifier_empty", "classifier_invalid", "classifier_out_of_range"}

func gatewayFailureCode(code string) bool {
	return one(code, "classification_unverified", "generation_after_classifier_failure", "rejection_unverified",
		"unexpected_route", "classification_failed", "missing_effort", "gateway_changed", "probe_unavailable",
		routing.ControllerGroup+":effort_mapping", routing.WorkerGroup+":effort_mapping")
}

func (row gatewaySample) matches(index int) bool {
	group, path, model := routing.ControllerGroup, "/v1/responses", routing.ControllerModel
	if index >= 12 {
		group, path, model = routing.WorkerGroup, "/v1/chat/completions", routing.WorkerModel
	}
	_, name, _ := strings.Cut(model, "/")
	i := index % 12
	if row.Group != group || row.Endpoint != path || !gatewayVersion.MatchString(row.Gateway) || row.Requested != "high" ||
		row.Stream == nil || *row.Stream != (i >= 8) || row.Passed == nil || *row.Passed != (row.Failure == nil) ||
		row.GenerationCalls == nil || *row.GenerationCalls < 0 || row.Receipts == nil || *row.Receipts < 0 || row.ClassifierCalls < 0 ||
		row.HTTP < 100 || row.HTTP > 599 || !one(row.Model, name, "unknown") || row.Sent != "unknown" && !slices.Contains(gatewayEfforts, row.Sent) {
		return false
	}
	if i >= 4 {
		return row.Scenario == gatewayFaults[i%4] && row.Target == nil && (!*row.Passed ||
			row.HTTP >= 400 && row.ClassifierCalls > 0 && *row.GenerationCalls == 0 && row.Model == "unknown" && row.Sent == "unknown")
	}
	return row.Scenario == "control" && row.Target != nil && *row.Target == gatewayEfforts[i+1] && (!*row.Passed ||
		row.HTTP == 200 && row.Model == name && row.ClassifierCalls == 1 && *row.GenerationCalls == 1 && *row.Receipts == 1 && row.Sent != "unknown")
}

func parseGatewayReport(raw []byte, exit int) *gatewayReport {
	var report gatewayReport
	if decode(raw, &report) != nil || report.Models != "synthetic" || report.Passed == nil || report.Failures == nil || report.Rows == nil || len(report.Rows) > 24 {
		return nil
	}
	if (exit != 0 && exit != 1) || *report.Passed != (exit == 0) || *report.Passed != (len(report.Failures) == 0) {
		return nil
	}
	for _, code := range report.Failures {
		if !gatewayFailureCode(code) {
			return nil
		}
	}
	if slices.Contains(report.Failures, "probe_unavailable") {
		if !one(report.Group, routing.ControllerGroup, routing.WorkerGroup) || !one(report.Error, "FileNotFoundError", "PermissionError", "RuntimeError", "OSError", "TimeoutExpired", "CalledProcessError", "ConnectionRefusedError", "ConnectionResetError", "TimeoutError", "RemoteDisconnected", "BadStatusLine", "IncompleteRead", "UnicodeDecodeError", "HTTPException", "BrokenPipeError") {
			return nil
		}
	} else if report.Error != "" || report.Group != "" || len(report.Rows) != 24 {
		return nil
	}
	var fields struct {
		Rows []map[string]json.RawMessage `json:"offline_routing"`
	}
	if json.Unmarshal(raw, &fields) != nil || len(fields.Rows) != len(report.Rows) {
		return nil
	}
	for i, row := range report.Rows {
		if len(fields.Rows[i]) != 15 || !row.matches(i) || row.Failure != nil && !slices.Contains(report.Failures, *row.Failure) {
			return nil
		}
		if row.Gateway != report.Rows[0].Gateway && !slices.Contains(report.Failures, "gateway_changed") {
			return nil
		}
	}
	if *report.Passed {
		for _, offset := range []int{0, 12} {
			ranks := make([]int, 4)
			for i := range ranks {
				ranks[i] = slices.Index(gatewayEfforts, report.Rows[offset+i].Sent)
			}
			if !slices.IsSorted(ranks) || ranks[0] == ranks[3] {
				return nil
			}
		}
	}
	return &report
}

func gatewayCheckCLI(ctx context.Context, args []string) error {
	configured := len(args) == 1 && args[0] == "--configured"
	if len(args) != 0 && !configured {
		return errors.New("usage: swarmctl gateway-check [--configured]")
	}
	fail := func(reason string) error {
		printJSON(object{"models": "synthetic", "passed": false, "failures": []string{reason}, "offline_routing": []gatewaySample{}})
		return fmt.Errorf("gateway-check: %s", reason)
	}
	var before gatewayIdentity
	var lock *os.File
	if configured {
		var reason string
		lock, reason = beginGatewayCheck(ctx)
		if reason != "" {
			return fail(reason)
		}
		defer lock.Close()
		before, reason = configuredGateway(ctx)
		if reason != "" {
			return fail(reason)
		}
	}
	root, err := os.MkdirTemp("", "swarm-gateway-")
	if err != nil {
		return fail("probe_unavailable")
	}
	defer os.RemoveAll(root)
	sub, cancel := context.WithTimeout(ctx, 210*time.Second)
	defer cancel()
	cmd := exec.CommandContext(sub, "python3", "-I", "-B", "-c", `import sys
if sys.version_info < (3, 11): sys.exit(78)
exec(compile(sys.stdin.buffer.read(), 'gateway_check.py', 'exec'))`)
	cmd.Env = []string{"HOME=" + root, "TMPDIR=" + root, "PATH=" + os.Getenv("PATH"), "LANG=C"}
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(integrations.GatewayCheck())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	out := &capped{limit: 64 << 10}
	cmd.Stdout = out
	err = cmd.Run()
	if errors.Is(sub.Err(), context.DeadlineExceeded) {
		return fail("timeout")
	}
	if sub.Err() != nil {
		return fail("cancelled")
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 78 {
		return fail("python_unavailable")
	}
	exit := cmd.ProcessState.ExitCode()
	report := parseGatewayReport(out.Bytes(), exit)
	if out.overflow || report == nil || err != nil && exit == 0 {
		return fail("invalid_report")
	}
	if configured {
		after, reason := configuredGateway(ctx)
		if reason != "" || after != before || !before.matches(report) {
			return fail("gateway_changed")
		}
		if ctx.Err() != nil {
			return fail("cancelled")
		}
		if exit == 0 && os.Remove(gatewayBlockPath()) != nil {
			return fail("gateway_state_unavailable")
		}
	}
	printJSON(report)
	if exit != 0 {
		return errors.New("gateway-check: classification check did not pass")
	}
	return nil
}
