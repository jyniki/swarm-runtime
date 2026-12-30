package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestStudioSetupProviderPreview(t *testing.T) {
	_, repo := fixture(t)
	dir := filepath.Dir(repo)
	t.Setenv("SWARM_HOME", filepath.Join(dir, "studio"))
	t.Setenv("SWARM_ADDR", "127.0.0.1:0")
	t.Setenv("SWARM_CONTROLLER_KEY", "PRIVATE_SECRET")
	args := []string{"--name", "demo", "--project", repo}
	file := filepath.Join(dir, "PRIVATE_FILE.json")
	endpoints := adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", ControllerModel: "demo/boss", WorkerModel: "demo/worker", Controller: "https://primary.example.org/v1", Worker: "http://127.0.0.1:7123/v1"}
	must(t, os.WriteFile(file, jsonBytes(endpoints), 0600))
	preview := func(flags ...string) object {
		t.Helper()
		var b bytes.Buffer
		must(t, studioSetupOutput(t.Context(), append(args, flags...), &b))
		if strings.Contains(b.String(), "PRIVATE_") {
			t.Fatal("preview disclosed private data")
		}
		var out object
		must(t, json.Unmarshal(b.Bytes(), &out))
		return out
	}
	bare := preview()
	if _, ok := bare["providers"]; ok {
		t.Fatal("unconfigured preview included providers")
	}
	fromFile := preview("--providers", file)
	manual := preview("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", endpoints.Controller, "--worker-url", endpoints.Worker, "--controller-model", endpoints.ControllerModel, "--worker-model", endpoints.WorkerModel)
	var got adapter.Endpoints
	must(t, decode(jsonBytes(fromFile["providers"]), &got))
	pin, ok := fromFile["fingerprint"].(string)
	if !ok || pin == "" || pin == bare["fingerprint"] || got != endpoints || !bytes.Equal(jsonBytes(fromFile), jsonBytes(manual)) {
		t.Fatal("preview did not bind exactly the reviewed endpoints")
	}
	endpoints.WorkerModel = "demo/new-worker"
	must(t, os.WriteFile(file, jsonBytes(endpoints), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := studioSetup(ctx, append(args, "--providers", file, "--confirm", pin)); err == nil || !strings.Contains(err.Error(), "review a new preview") {
		t.Fatal("accepted changed file or failed to request review", err)
	}
	if _, err := os.Lstat(home()); !os.IsNotExist(err) {
		t.Fatal("preview or failed confirmation initialized a home")
	}
}

func TestStudioSetupRejectsUnsafeProviders(t *testing.T) {
	_, repo := fixture(t)
	dir := filepath.Dir(repo)
	t.Setenv("SWARM_HOME", filepath.Join(dir, "studio"))
	t.Setenv("SWARM_ADDR", "127.0.0.1:0")
	file := filepath.Join(dir, "PRIVATE_PROVIDERS.json")
	nested := filepath.Join(repo, "providers.json")
	link := filepath.Join(dir, "link.json")
	const u = "https://example.org/v1"
	valid := jsonBytes(adapter.Endpoints{ControllerProtocol: "responses", WorkerProtocol: "chat/completions", ControllerModel: "demo/boss", WorkerModel: "demo/worker", Controller: u, Worker: u})
	for _, path := range []string{file, nested} {
		must(t, os.WriteFile(path, valid, 0600))
	}
	must(t, os.Symlink(nested, link))
	reject := func(flags ...string) {
		t.Helper()
		var b bytes.Buffer
		err := studioSetupOutput(t.Context(), append([]string{"--name", "demo", "--project", repo}, flags...), &b)
		if err == nil || strings.Contains(err.Error(), "PRIVATE_") || b.Len() != 0 {
			t.Fatal("accepted invalid input or disclosed private data")
		}
		if _, e := os.Lstat(home()); !os.IsNotExist(e) {
			t.Fatal("invalid setup created home")
		}
	}
	for _, path := range []string{"", "relative.json", dir, nested, link, filepath.Join(dir, "PRIVATE_MISSING")} {
		reject("--providers", path)
	}
	reject("--providers", file, "--providers", file)
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--worker-url", u, "--classifier-url", u)
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--worker-url", u)
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--worker-url", u, "--controller-model", "demo/boss", "--worker-model", "demo/worker", "--providers", file)
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--worker-url", u, "--controller-model", "demo/boss", "--worker-model", "demo/worker", "--worker-url", u)
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--controller-model", "demo/boss", "--worker-model", "demo/worker", "--worker-url", "")
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--controller-model", "demo/boss", "--worker-model", "demo/worker", "--worker-url", "https://PRIVATE_USER:PRIVATE_PASSWORD@example.org/v1")
	reject("--controller-protocol", "responses", "--worker-protocol", "chat/completions", "--controller-url", u, "--controller-model", "demo/boss", "--worker-model", "demo/worker", "--worker-url", u+"?token=PRIVATE_SECRET")
	for _, bad := range []string{strings.Replace(string(valid), `{`, `{"classifier":"https://example.org/v1","classifier_model":"demo/rank",`, 1), `{}`, string(valid) + `{}`, strings.Replace(string(valid), `{`, `{"api_key":"PRIVATE_KEY",`, 1), strings.Replace(string(valid), `{`, `{"worker":"https://example.org/v1",`, 1), strings.Replace(string(valid), u, "", 1), strings.Replace(string(valid), u, "http://example.org/v1", 1), string(valid) + strings.Repeat(" ", 1<<20)} {
		must(t, os.WriteFile(file, []byte(bad), 0600))
		reject("--providers", file)
	}
}

func TestStudioSetupAcceptsProviderFileKeysWithoutPreviewDisclosure(t *testing.T) {
	_, repo := fixture(t)
	dir := filepath.Dir(repo)
	t.Setenv("SWARM_HOME", filepath.Join(dir, "studio-keys"))
	t.Setenv("SWARM_ADDR", "127.0.0.1:0")
	file := filepath.Join(dir, "provider-keys.json")
	endpoints := adapter.Endpoints{
		ControllerProtocol: "responses", WorkerProtocol: "chat/completions",
		ControllerModel: "demo/boss", WorkerModel: "demo/worker",
		Controller: "https://primary.example.org/v1", Worker: "http://127.0.0.1:7123/v1",
		ControllerKey: "controller-secret", WorkerKey: "worker-secret",
	}
	must(t, os.WriteFile(file, jsonBytes(endpoints), 0600))
	var out bytes.Buffer
	must(t, studioSetupOutput(t.Context(), []string{"--name", "demo", "--project", repo, "--providers", file}, &out))
	if strings.Contains(out.String(), "secret") || strings.Contains(out.String(), "controller_key") {
		t.Fatal("provider key leaked in setup preview")
	}
	var plan struct {
		Providers adapter.Endpoints `json:"providers"`
	}
	must(t, json.Unmarshal(out.Bytes(), &plan))
	if plan.Providers.ControllerKey != "" || plan.Providers.WorkerKey != "" {
		t.Fatal("provider key leaked in public preview")
	}
	var reviewed map[string]any
	must(t, json.Unmarshal(out.Bytes(), &reviewed))
	fingerprint, ok := reviewed["fingerprint"].(string)
	if !ok || fingerprint == "" {
		t.Fatal("missing setup fingerprint")
	}
	endpoints.WorkerKey = "rotated-worker-secret"
	must(t, os.WriteFile(file, jsonBytes(endpoints), 0600))
	if err := studioSetupOutput(t.Context(), []string{"--name", "demo", "--project", repo, "--providers", file, "--confirm", fingerprint}, &bytes.Buffer{}); err == nil {
		t.Fatal("accepted provider key drift after preview")
	}
}
