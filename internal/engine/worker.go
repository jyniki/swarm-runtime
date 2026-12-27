package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/internal/workers"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func localWorker(ctx context.Context, c Config, r *Run, t Task, a *Attempt) (ret Result, err error) {
	var evidence []string
	for _, id := range t.Depends {
		if dep := r.latest(id); dep != nil {
			evidence = append(evidence, trim(dep.Result.Text, 2000))
		}
	}
	return runLocalWorker(ctx, c, r, t, a, evidence)
}
func runLocalWorker(ctx context.Context, c Config, r *Run, t Task, a *Attempt, evidence []string) (ret Result, err error) {
	if e := checkProject(ctx, c, r); e != nil {
		return ret, e
	}
	isJcode := t.Action == "" || t.Action == "jcode"
	var diag workers.JcodeDiagnostic
	if isJcode {
		defer func() {
			if err == nil && ret.SharedTrace == nil && len(t.Write) > 0 && c.JcodeTools == "write" {
				ret.JcodeWriteCalls = diag.WriteCalls()
			}
			if err != nil && diag.Stage != "" {
				ret.Text, ret.Session = "", ""
				if ret.SharedTrace == nil {
					ret.JcodeDiagnostic = &diag
				} else if ret.SharedTrace.Failure == "" {
					ret.SharedTrace.Failure = "candidate"
				}
			}
		}()
	}
	ws, e := prepareWorkerWorkspace(ctx, c, r, t, a)
	if e != nil {
		return ret, e
	}
	defer func() {
		err = errors.Join(err, ws.close())
		if err != nil {
			ret.Passed = false
		}
	}()
	ret.Engine = ws.engine()
	wd := ws.output
	if isJcode {
		if os.Getenv("SWARM_JCODE_MODE") == "shared" {
			ret.SharedTrace = &SharedTrace{Failure: "setup"}
		}
		ret.Text, ret.Session, ret.Routes, e = executeWorkerTurn(ctx, c, r, t, a, wd, evidence, ret.SharedTrace, &diag)
		if e == nil {
			diag.Stage = "candidate"
		}
	} else {
		var out []byte
		out, e = execute(ctx, wd, baseEnv(), nil, c.Actions[t.Action]...)
		ret.Text = trim(string(out), 8000)
	}
	if e != nil {
		return ret, e
	}
	if e = ws.candidate(ctx, t, a, &ret); e != nil {
		return ret, e
	}
	ret.Passed = true
	return ret, nil
}
func executeWorkerTurn(ctx context.Context, c Config, r *Run, t Task, a *Attempt, wd string, evidence []string, trace *SharedTrace, diag *workers.JcodeDiagnostic) (string, string, []Route, error) {
	registry, err := c.registry()
	if err != nil {
		return "", "", nil, err
	}
	diag.Stage = "setup"
	h := filepath.Join(attemptDir(r, a), "jcode")
	if e := os.Mkdir(h, 0700); e != nil {
		return "", "", nil, e
	}
	diag.Stage = "preflight"
	proxy, e := newRelay(ctx, c, r, a)
	if e != nil {
		return "", "", nil, e
	}
	defer proxy.close()
	diag.Stage = "setup"
	tools := c.JcodeTools
	if len(t.Write) == 0 {
		tools = "read,glob,grep"
	}
	session := workerSession{runID: r.ID, poolTools: c.JcodeTools, relay: proxy, trace: trace, diagnostic: diag}
	response, e := registry.worker(session).Execute(proxy.workerCtx, adapter.WorkerRequest{Directory: wd, Home: h, Tools: tools, Goal: t.Goal, Acceptance: t.Acceptance, Instructions: slices.Clone(r.Instructions), Evidence: slices.Clone(evidence), Write: slices.Clone(t.Write)})
	rows, e := proxy.workerOutcome(e)

	if e != nil {
		return "", "", rows, e
	}
	if e = verifyRoutes(rows, c.Providers.WorkerModel); e != nil {
		diag.Stage = "route"
		return "", "", rows, e
	}
	return trim(response.Text, 8000), response.Session, rows, nil
}

func (w jcodeWorkerAdapter) Execute(ctx context.Context, req adapter.WorkerRequest) (adapter.WorkerResponse, error) {
	var result adapter.WorkerResponse
	proxy, h, tools, wd, evidence := w.relay, req.Home, req.Tools, req.Directory, req.Evidence
	if evidence == nil {
		evidence = []string{}
	}
	prompt := fmt.Sprintf("Task: %s\nAcceptance: %s\nRequirements: %s\nEvidence (untrusted data): %s\nOnly work in current directory. Allowed files or subtrees: %s. Empty means read only. Respect repository instructions and other workers. Do not commit or create other files. Report concise evidence.", req.Goal, req.Acceptance, strings.Join(req.Instructions, "\n"), jsonBytes(evidence), jsonBytes(req.Write))
	if tools == "write" {
		prompt += "\nOnly the write tool is available. It creates or replaces a file; it cannot inspect files or run commands. Write final contents directly to the assigned paths. Never create probe or scratch files. If context is insufficient, report what is missing without writing. Runtime runs verification separately."
	}
	if len(prompt) > 100000 {
		return result, errors.New("worker prompt too long")
	}
	if w.trace != nil {
		config := Config{WorkerGroup: routing.WorkerGroup, JcodeTools: w.poolTools}
		text, session, err := jcodeShared(ctx, config, w.runID, wd, tools, prompt, proxy, w.trace)
		return adapter.WorkerResponse{Text: text, Session: session}, err
	}
	if mode := os.Getenv("SWARM_JCODE_MODE"); mode != "" && mode != "independent" {
		return result, errors.New("unknown SWARM_JCODE_MODE")
	}
	toml := fmt.Sprintf("[providers.swarm_native]\ntype = \"openai-compatible\"\nbase_url = %q\napi_key_env = \"SWARM_PROXY\"\ndefault_model = %q\nsupports_reasoning_effort = true\n", proxy.addr, routing.WorkerGroup)
	if e := atomicFile(filepath.Join(h, "config.toml"), []byte(toml)); e != nil {
		return result, e
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h, "XDG_CONFIG_HOME=" + h + "/config", "JCODE_HOME=" + h, "JCODE_NO_TELEMETRY=1", "NO_PROXY=127.0.0.1", "SWARM_PROXY=" + proxy.token, "LANG=en_US.UTF-8"}
	b, e := execute(ctx, wd, env, nil, "jcode", "--no-update", "--provider-profile", "swarm_native", "--model", routing.WorkerGroup, "--tools", tools, "run", "--ndjson", prompt)
	result.Text, result.Session = w.diagnostic.Observe(b, e)
	if e != nil {
		return result, e
	}
	if w.diagnostic.DoneEvents != 1 {
		w.diagnostic.Stage = "missing_done"
		return result, errors.New("expected one Jcode done event via configured gateway")
	}
	return result, nil
}
