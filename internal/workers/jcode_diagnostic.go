package workers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"syscall"
)

// Positive statuses are child exit codes. Negative statuses preserve signals
// separately from the supervisor's own, expected SIGKILL.
type ChildStatus int

func (s ChildStatus) Error() string {
	if s < 0 {
		return fmt.Sprintf("signal %d", -s)
	}
	return fmt.Sprintf("exit status %d", s)
}

func ExitStatus(exit *exec.ExitError) ChildStatus {
	if code := exit.ExitCode(); code > 0 {
		return ChildStatus(code)
	}
	return -ChildStatus(exit.Sys().(syscall.WaitStatus).Signal())
}

// Attached only to the failed attempt. Tool messages are untrusted: never
// retain names, payloads, paths, error descriptions or session identifiers.
type JcodeDiagnostic struct {
	Stage         string `json:"stage"`
	ExitCode      int    `json:"exit_code,omitempty"`
	Signal        int    `json:"signal,omitempty"`
	ToolStarts    int    `json:"tool_starts"`
	ToolCalls     int    `json:"tool_calls"`
	ToolResults   int    `json:"tool_results"`
	ToolErrors    int    `json:"tool_errors"`
	ErrorEvents   int    `json:"error_events"`
	DoneEvents    int    `json:"done_events"`
	InvalidEvents int    `json:"invalid_events"`
	writeCalls    int
}

func (d JcodeDiagnostic) WriteCalls() int { return d.writeCalls }

func (d JcodeDiagnostic) Valid() bool {
	return slices.Contains([]string{"setup", "preflight", "timeout", "cancelled", "exit", "signal", "process", "route", "missing_done", "candidate"}, d.Stage) &&
		(d.Stage == "exit" && d.ExitCode > 0 && d.ExitCode <= 255 || d.Stage != "exit" && d.ExitCode == 0) &&
		(d.Stage == "signal" && d.Signal > 0 && d.Signal <= 127 || d.Stage != "signal" && d.Signal == 0) &&
		min(d.ToolStarts, d.ToolCalls, d.ToolResults, d.ToolErrors, d.ErrorEvents, d.DoneEvents, d.InvalidEvents) >= 0 && d.ToolErrors <= d.ToolResults
}

// The managed supervisor and direct node-exec paths return different error
// types. Do not infer success or retryability from NDJSON or HTTP status.
func (d *JcodeDiagnostic) processFailure(err error) {
	var status ChildStatus
	var exit *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		d.Stage = "timeout"
		return
	case errors.Is(err, context.Canceled):
		d.Stage = "cancelled"
		return
	case errors.As(err, &exit):
		status = ExitStatus(exit)
	case !errors.As(err, &status):
		d.Stage = "process"
		return
	}
	if status < 0 {
		d.Stage = "signal"
		d.Signal = -int(status)
	} else {
		d.Stage = "exit"
		d.ExitCode = int(status)
	}
}

func (d *JcodeDiagnostic) Observe(out []byte, err error) (text, session string) {
	if err != nil {
		d.processFailure(err)
	}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 8192), 16<<20)
	stages := map[string]string{}
	complete := err == nil
	d.writeCalls = 0
	for scanner.Scan() {
		var ev struct {
			Type, Text, ID, Name string
			Session              string          `json:"session_id"`
			Error                json.RawMessage `json:"error"`
		}
		if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.Type == "" {
			d.InvalidEvents++
			continue
		}
		if d.DoneEvents != 0 {
			complete = false
		}
		switch ev.Type {
		case "tool_start":
			d.ToolStarts++
			complete = complete && ev.ID != "" && ev.Name == "write" && stages[ev.ID] == ""
			stages[ev.ID] = ev.Type
		case "tool_exec":
			d.ToolCalls++
			complete = complete && ev.Name == "write" && stages[ev.ID] == "tool_start"
			stages[ev.ID] = ev.Type
		case "tool_done":
			d.ToolResults++
			complete = complete && ev.Name == "write" && stages[ev.ID] == "tool_exec" && bytes.Equal(ev.Error, []byte("null"))
			stages[ev.ID] = ev.Type
			if len(ev.Error) > 0 && !bytes.Equal(ev.Error, []byte("null")) {
				d.ToolErrors++
			}
		case "error":
			d.ErrorEvents++
		case "done":
			d.DoneEvents++
			if err == nil && d.DoneEvents == 1 {
				text, session = ev.Text, ev.Session
			}
		}
	}
	if scanner.Err() != nil {
		d.InvalidEvents++
	}
	if complete && d.DoneEvents == 1 && d.InvalidEvents == 0 && d.ErrorEvents == 0 && d.ToolResults == len(stages) {
		d.writeCalls = d.ToolResults
	}
	return text, session
}
