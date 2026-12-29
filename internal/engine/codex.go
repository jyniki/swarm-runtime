package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func requestDecision(ctx context.Context, c Config, r *Run, a *Attempt, commander adapter.Commander, prompt string) ([]byte, []Route, error) {
	dir := attemptDir(r, a)
	proxy, e := newRelay(ctx, c, r, a)
	if e != nil {
		return nil, nil, e
	}
	defer proxy.close()
	h := filepath.Join(dir, "codex")
	if e = os.Mkdir(h, 0700); e != nil {
		return nil, nil, e
	}
	catalogPath := filepath.Join(h, "models.json")
	if e = writeCatalog(catalogPath, c.Providers.ControllerModel); e != nil {
		return nil, nil, e
	}
	b, e := commander.Decide(ctx, adapter.DecisionRequest{Directory: dir, Catalog: catalogPath, Model: c.Providers.ControllerModel, Relay: proxy.addr, Token: proxy.token, Prompt: prompt})
	routes := proxy.snapshot()

	if e == nil {
		e = verifyRoutes(routes, c.Providers.ControllerModel, c.Providers.ControllerProtocol)
	}
	if e != nil {
		return nil, routes, e
	}
	return b, routes, nil
}

func (codexCommanderAdapter) Decide(ctx context.Context, req adapter.DecisionRequest) ([]byte, error) {
	dir := req.Directory
	h := filepath.Dir(req.Catalog)
	toml := fmt.Sprintf(`model_provider = "swarm_native"
web_search = "disabled"
model_catalog_json = %q
model = %q
[model_providers.swarm_native]
name = "Swarm"
base_url = %q
wire_api = "responses"
env_key = "SWARM_PROXY"
request_max_retries = 0
stream_max_retries = 0
`, req.Catalog, req.Model, req.Relay)
	if e := atomicFile(filepath.Join(h, "config.toml"), []byte(toml)); e != nil {
		return nil, e
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h, "CODEX_HOME=" + h, "SWARM_PROXY=" + req.Token, "NO_PROXY=127.0.0.1", "LANG=en_US.UTF-8"}
	args := []string{
		"codex", "exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--model", req.Model,
		"-c", "mcp_servers={}", "-c", "analytics.enabled=false",
		"--json", "--output-last-message", filepath.Join(dir, "decision.txt"), "-",
	}
	if _, err := execute(ctx, dir, env, []byte(req.Prompt), args...); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "decision.txt"))
}
