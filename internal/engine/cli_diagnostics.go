package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func printJSON(x any) { b, _ := json.MarshalIndent(x, "", "  "); fmt.Println(string(b)) }
func diagnosticCLI(ctx context.Context, op string, sources providerSources) error {
	data := map[string]any{"version": Version, "protocol": Protocol, "check": op, "ok": false}
	fail := func(code, message string) error {
		data["code"], data["error"] = code, message
		printJSON(data)
		return errors.New(message)
	}
	c, err := configWithSources(sources)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && pathErr.Path == filepath.Join(home(), "config.json") {
			if errors.Is(err, os.ErrNotExist) {
				return fail(protocol.CodeNotFound, "config.json missing; check SWARM_HOME or initialize an empty directory")
			}
			return fail(protocol.CodeUnavailable, "cannot read config.json; check file access")
		}
		return fail(protocol.CodeContractMismatch, "configuration or state rejected; check the current format, instance and adapter bindings")
	}
	data["home"], data["adapters"] = home(), c.bindings()

	required := map[string]bool{"git": true, "codex": true, "jcode": true, "layerfs": c.Workspace == "layerfs", "ssh": len(c.Nodes) > 0}
	checks := []map[string]any{}
	allBinaries := []string{"git", "layerfs", "codex", "claude", "jcode", "ssh", "orca", "t3", "multica"}
	var missing []string
	for _, bin := range allBinaries {
		path, err := exec.LookPath(bin)
		if err != nil {
			path = ""
		}
		data[bin] = path
		check := map[string]any{"name": bin, "required": required[bin], "available": path != ""}
		if path != "" {
			check["path"] = path
		}
		checks = append(checks, check)
		if required[bin] && path == "" {
			missing = append(missing, bin)
		}
	}
	status, probes, err := probeRoutes(ctx, c)
	data["route_checks"] = probes
	data["routing"] = status
	data["route_available"] = err == nil
	data["nodes"] = c.Nodes
	data["checks"] = checks
	if err != nil {
		data["route_error"] = err.Error()
		return fail(protocol.CodeUnavailable, "Native provider configuration failed: "+err.Error())
	}
	if op == "doctor" && len(missing) > 0 {
		return fail(protocol.CodeUnavailable, "required tools unavailable: "+strings.Join(missing, ", "))
	}
	data["ok"] = true
	printJSON(data)
	return nil
}
