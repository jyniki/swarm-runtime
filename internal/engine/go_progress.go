package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

var goSuite = []string{"go", "test", "-json", "./..."}

type goPackage struct {
	done, failed bool
	tests        map[string]string
}

func goFailures(check string, out []byte) (*TestProgress, string) {
	if len(out) >= 16<<20 || !bytes.HasSuffix(out, []byte("\n")) {
		return nil, ""
	}
	packages := map[string]*goPackage{}
	output := map[string]string{}
	for line := range bytes.Lines(out) {
		var event struct{ Package, Test, Action, Output string }
		if json.Unmarshal(line, &event) != nil || event.Package == "" || strings.ContainsAny(event.Package+event.Test, "\x00\r\n") {
			return nil, ""
		}
		pkg := packages[event.Package]
		if event.Action == "start" && event.Test == "" && pkg == nil {
			packages[event.Package] = &goPackage{tests: map[string]string{}}
			continue
		}
		if pkg == nil || pkg.done {
			return nil, ""
		}
		name := event.Test
		switch event.Action {
		case "output":
			if name != "" && pkg.tests[name] == "running" {
				id := event.Package + "\x00" + name
				if len(output[id]) < 600 {
					output[id] += event.Output
				}
			}
		case "run":
			if name == "" || pkg.tests[name] != "" {
				return nil, ""
			}
			pkg.tests[name] = "running"
		case "pause", "cont":
			if pkg.tests[name] != "running" {
				return nil, ""
			}
		case "fail", "pass", "skip":
			if name == "" {
				if pkg.failed != (event.Action == "fail") {
					return nil, ""
				}
				pkg.done = true
			} else {
				if pkg.tests[name] != "running" {
					return nil, ""
				}
				pkg.tests[name] = event.Action
				pkg.failed = pkg.failed || event.Action == "fail"
			}
		default:
			return nil, ""
		}
	}
	var inventory, ran, failures []string
	var example string
	failed := map[string]bool{}
	for path, pkg := range packages {
		if !pkg.done {
			return nil, ""
		}
		inventory = append(inventory, path)
		for test, status := range pkg.tests {
			id := path + "\x00" + test
			switch status {
			case "running":
				return nil, ""
			case "skip":
				inventory = append(inventory, id)
				continue
			case "fail":
				failed[id] = true
			}
			ran = append(ran, id)
		}
	}
	if len(failed) == 0 {
		return nil, ""
	}
	slices.Sort(inventory)
	slices.Sort(ran)
	stats := &TestProgress{Suite: digest(jsonBytes([]any{check, inventory, ran})), Total: len(ran)}
	for index, id := range ran {
		if failed[id] {
			stats.Failed = append(stats.Failed, index)
			if example == "" {
				example = trim(output[id], 600)
			}
			if len(failures) < 20 {
				failures = append(failures, strings.Replace(id, "\x00", "/", 1))
			}
		}
	}
	return stats, fmt.Sprintf("%d of %d tests failed: %s\n%s", len(stats.Failed), stats.Total, trim(strings.Join(failures, ", "), 1024), example)
}

func goBuildFailure(out []byte) string {
	var compiler, fallback strings.Builder
	failedBuilds := map[string]bool{}
	failedPackages := map[string]bool{}
	for line := range bytes.Lines(out) {
		var event struct{ Action, ImportPath, Package, Test, FailedBuild string }
		if json.Unmarshal(line, &event) != nil || event.Test != "" {
			continue
		}
		switch event.Action {
		case "build-fail":
			if event.ImportPath != "" {
				failedBuilds[event.ImportPath] = true
			}
		case "fail":
			failedPackages[event.Package] = true
			if event.FailedBuild != "" {
				failedBuilds[event.FailedBuild] = true
			}
		}
	}
	const limit = 1500
	buildOutput := map[string]string{}
	for line := range bytes.Lines(out) {
		var event struct{ Action, ImportPath, Package, Test, Output string }
		if json.Unmarshal(line, &event) != nil || event.Test != "" {
			continue
		}
		switch {
		case event.Action == "build-output" && event.ImportPath != "":
			buildOutput[event.ImportPath] += event.Output
		case event.Action == "output" && event.Package != "" && failedPackages[event.Package] && fallback.Len() < limit:
			fallback.WriteString(event.Output)
		}
	}
	for path, output := range buildOutput {
		if failedBuilds[path] {
			compiler.WriteString(output)
		}
	}
	if compiler.Len() == 0 {
		for path, output := range buildOutput {
			for failed := range failedBuilds {
				if goBuildPackage(path) == goBuildPackage(failed) {
					compiler.WriteString(output)
					break
				}
			}
		}
	}
	for _, output := range []string{compiler.String(), fallback.String()} {
		if detail := strings.TrimSpace(output); detail != "" {
			if len(detail) > limit {
				return strings.ToValidUTF8(detail[:limit-len("…")], "") + "…"
			}
			return detail
		}
	}
	return "Go test failed without a complete test inventory"
}

func goBuildPackage(path string) string {
	if index := strings.IndexByte(path, ' '); index >= 0 {
		return path[:index]
	}
	return path
}
