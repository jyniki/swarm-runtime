# Swarm Runtime 4.0.0-alpha.7

[简体中文](README.md) · English · [Architecture](#architecture) · [Clients](#choose-one-client) · [Release scope](docs/release-6.md) · [Apache 2.0](LICENSE)

Give Swarm a goal, a set of files it may change and checks it must pass. It returns a Git worktree with staged changes, check results and a patch digest. You decide whether to accept, merge or release the work.

Swarm runs as a standalone Go service with a CLI. Codex plans and reviews the work, Jcode runs independent tasks in parallel, and the native router selects reasoning effort per turn. The default policy is L3 with strict checks.

**Alpha availability:** The demo uses no model account. Synthetic tests do not establish live model compatibility or quota.

## Five-minute demo

Run these commands at the root of the source revision containing this README. You need Git, Make, Go 1.26.12 or newer and Python 3.11 or newer. The first build needs a populated Go module cache or access to download dependencies. This is a `swarm/6` development candidate. Use the scripts from the same checkout as the binary; `@latest` may differ.

```sh
make build
bin/swarmctl version
trial=$(mktemp -d)
python3 -B integrations/quickstart.py --bin bin/swarmctl --output "$trial/result"
python3 -B integrations/quickstart.py --verify "$trial/result"
```

The demo starts a real coordinator in a temporary Git repository. Two fixed actions implement interval normalization and JSON serialization. No model, account or desktop app is required. Look for `"models": "synthetic"`, `"counts": [1, 2, 1]` (one run, two parallel workers, one integration) and `3 checks passed`.

`--output` requires a new directory. It leaves `delivery.patch`, `evidence.json` and `verify.py` there after the service exits. Repeat the last command at any time. It checks the evidence and patch digest, replays the patch in a private Git index and compares both files with the expected demo before running the checks. It leaves the export untouched. This checks consistency for the fixed demo, not provenance or live model behavior.

To try session recovery, run `make demo-acp` without a desktop app, or `make demo-t3` if the T3 Code CLI is installed. The first restarts the ACP provider and loads the saved conversation. The second restarts a temporary T3 server and queries the same thread. Look for `"restored": true` and `"counts": [1, 1, 1]`: one run, one fixed verification task and one integration, still awaiting human review. Neither demo uses a model account.

## Install the CLI

**From a platform archive:** verify its source and SHA-256, then enter the extracted `swarm-runtime` directory. Run `./bin/swarmctl version` directly or install the four commands with Python 3.11+ (no Go or Make required):

```sh
python3 -I -B install.py install --bin "$HOME/.local/opt/swarm/current-build/bin"
"$HOME/.local/opt/swarm/current-build/bin/swarmctl" version
```

Stop services that use these commands before running `python3 -I -B install.py uninstall --bin "$HOME/.local/opt/swarm/current-build/bin"` from the original package. See the [platform installation guide](docs/INSTALL.md).

**From source:** `make build` also creates the `swarm`, `swarmd` and `swarm-mcp` aliases in `bin/`. Add that directory to your `PATH` or install all four commands in a dedicated directory:

```sh
make install BIN="$HOME/.local/opt/swarm/current-build/bin"
export PATH="$HOME/.local/opt/swarm/current-build/bin:$PATH"
swarmctl version
```

`BIN` defaults to `~/.local/bin`. The destination directory itself must not be a symlink. If any of the four names is taken, even by a dangling symlink, choose a fresh directory. Installation does not create an instance or start a service. `go install ./cmd/swarmctl` installs only `swarmctl`; use a separate `GOBIN` to avoid replacing an existing command. For local candidate archives, use the [matching runtime and demo packages](docs/release.md#在独立目录试运行).

To uninstall, stop services using these commands, return to the same source revision and explicitly name the original directory:

```sh
make uninstall BIN="$HOME/.local/opt/swarm/current-build/bin"
```

`make install` reserves `.swarm-install.json` beside the four commands. Uninstall removes only those commands and their matching receipt. It preserves the directory, other tools, instance state and delivery worktrees. Even for a default install, pass `BIN="$HOME/.local/bin"`. A missing receipt, a replaced command or a symlinked directory stops removal. Avoid concurrent edits. If the command reports `preserved files`, inspect the listed recovery directory. To reinstall, repeat the install command. This does not manage `go install`, portable directories without a receipt or older installations without a receipt.

## Architecture

![Independent clients connect to one Go coordinator with SQLite, worktrees and two model groups](docs/diagrams/rendered/swarm-architecture.en.svg)

[Diagram source](docs/diagrams/swarm-architecture.en.mmd) · [Go packages and client example](docs/runtime-packages.md) · [Protocol schema](docs/swarm-6-schema.json)

One coordinator owns scheduling, grants, SQLite state, receipts and delivery. Clients use the public interfaces. They do not read the database or schedule workers themselves. A run targets one Git repository. Git worktrees isolate tasks by default; optional LayerFS isolation needs separate validation. Integration still produces a Git worktree.

## From goal to delivery

![Validation, parallel execution, review, continuous repair, decisions and delivery](docs/diagrams/rendered/swarm-execution-flow.en.svg)

[Diagram source](docs/diagrams/swarm-execution-flow.en.mmd) · [Goal policy](docs/goal-contract.md) · [Receipts and events](docs/turns.md)

The coordinator pins the baseline and grant, records attempts against a revision and checks the integrated result. Failed checks and rejected reviews keep the run in repair until the goal is met or an explicit stop condition applies. A decision pauses affected work. A lost response calls for a receipt lookup with the original key, not a new submission. Closing a client does not cancel a run. The coordinator must stay online.

## Configure a model-backed project

This path uses model quota. Start with a trusted, disposable Git repository. For the [sample request](examples/request.json), commit only [verify.py](docs/sample-output/verify.py) at the repository root. Leave `double.py` and `square.py` for the workers. This is a separate exercise from the interval demo.

1. Set `SWARM_HOME` to a new or empty directory outside the repository and `SWARM_ADDR` to a free loopback address such as `127.0.0.1:8741`. Use the same values in both terminals. Run `swarmctl init --project /absolute/path/to/demo --name sample`, then `swarmctl project resolve sample`. For an existing instance use `swarmctl project add sample /absolute/path/to/demo` instead of `init`. Both commands check the project name, Git root, committed HEAD and instance location before saving the registration. If validation fails, correct the input and retry. Discovery by directory name or symlink does not grant access. Grants bind the resolved root, origin and baseline.
2. Merge the fields below into the generated `$SWARM_HOME/config.json`. Retain the other settings. The check runs project code; a file scope is not an OS sandbox.
3. Set the two provider URLs, model names and environment keys described below. Run `swarmctl doctor` and `swarmctl route-check` before starting `swarmctl serve`.

```json
{
  "checks": {"verify": ["python3", "-B", "verify.py"]},
  "project_checks": {"sample": ["verify"]},
  "require_checks": true
}
```

| Concept | What it controls | Example |
| --- | --- | --- |
| Agent | Executes a decision or a task | Codex plans and reviews; Jcode runs workers |
| Provider | Names the model provider, independently of the endpoint URL | `deepseek` in `deepseek/worker` |
| Model | Pins the generation model for each channel | `providers.controller_model` and `providers.worker_model` |
| Task | Determines the target effort for this turn | Scope, dependencies and acceptance criteria |

The [adapter contract](docs/adapter-contract.md) uses `effort=auto`. The built-in task policy selects effort locally without a separate inference call. There is no cross-model fallback. An explicit quota exhaustion stops work.

ModelKit maps a task target by the configured model prefix, regardless of the agent. `deepseek/` maps `low`, `medium`, `high`, `max` to `low`, `high`, `high`, `max`. `openai/` and other compatible prefixes map the same targets to `low`, `medium`, `high`, `xhigh`. This describes what Runtime sends, not what an upstream model supports. Unsupported requests do not trigger fallback.

`swarmctl evidence ID` separates `mapped_effort` and `sent_effort` from the response body's `reported_effort`. `reasoning_tokens` preserves a reported zero; missing usage is `null`. `evidence_source` identifies the strongest available signal, in order: `unsupported`, `conflict`, `confirmed`, `reported`, `observed`, `sent`, `unknown`. The optional `Swarm-Effective-Effort` response header is a service declaration, not proof of upstream execution. The required `effective_effort` field remains `unknown` without a valid service header. `effort_issue` records malformed evidence or parameter rejection. Use `swarmctl evidence ID --summary` for per-group counts. `swarmctl calibrate worker` shows the offline mapping or a 24-hour cache. Add `--confirm` to spend quota on one non-streaming text probe per distinct mapped level, stopping at the first failure. A successful probe only confirms generation.

Before setup, [test one model](docs/model-chain.md) with `swarmctl studio test-model worker BASE_URL PROVIDER/MODEL PROTOCOL CLIENT_UUID --confirm`. Use a fresh lowercase UUIDv4 for each check. This sends one short, potentially billable request using only `SWARM_WORKER_KEY`. Use `controller` and `SWARM_CONTROLLER_KEY` for Responses. Only `generated` confirms the expected reply. No project or instance is created.

After `swarmctl init`, merge `providers` into `$SWARM_HOME/config.json` and retain all other generated fields. Replace both URLs and model names. `native/7` requires explicit `provider/model` names. The provider prefix is stripped from the outbound request. Codex requires `responses`. Choose `responses`, `chat/completions`, or `messages` independently for Jcode. Messages requires a `deepseek/` model at `https://api.deepseek.com/anthropic`; enter its ID manually. Other protocols use `/v1`. There is no protocol fallback. Changing a protocol, name or URL invalidates the preview and prevents an existing run from using the changed policy. Use the API keys from your model provider or gateway. Swarm does not issue these keys. `SWARM_CONTROLLER_KEY` and `SWARM_WORKER_KEY` are Runtime environment variable names. For a shared endpoint, both may use the same key if it grants access to both models and APIs. Keep secrets out of JSON. For official OpenAI and DeepSeek endpoints, `route-check`, `doctor` and `serve` can [select existing API key variables per channel](docs/model-chain.md#原生-cli-选择官方变量).

`route-check` and `doctor` distinguish an absent key (`missing_key`) from a locally rejected value (`invalid_key`). Use a standalone provider API key. Placeholders and session-like values are rejected before dispatch. [Input checks](docs/model-chain.md#预检诊断与冷启动复验).

```json
{
  "providers": {
    "controller": "https://controller.example/v1",
    "worker": "https://worker.example/v1",
    "controller_model": "your-provider/your-controller-model",
    "controller_protocol": "responses",
    "worker_protocol": "chat/completions",
    "worker_model": "your-provider/your-worker-model"
  }
}
```

`models: configured` in the output of `integrations/live.py --execute` means the configured service was used. A passing task does not attest to model origin. Check provider records separately.

Before a live demo, run `python3 -B integrations/live.py --preflight` from the built source checkout. This checks local tools, `~/.config/swarm/providers.json` and the presence and format of `SWARM_CONTROLLER_KEY` and `SWARM_WORKER_KEY`. Exit 0 means local inputs are ready; no model is contacted and no task is dispatched. [Preflight details](docs/model-chain.md#真实模型验收前的离线预检).

Add `--providers /absolute/path/to/providers.json` to use a Studio export directly. An invalid or missing export never falls back to the default file. Live execution with an explicit file also requires `--expect-policy` with the `policy_fingerprint` from the reviewed preflight. Keys stay in the process environment and are not part of the export or fingerprint.

New configurations do not impose a total runtime, attempt, repair, model request or follow-up question cap. Explicitly configured `max_run_seconds` (including paused time), `max_attempts`, Goal `budget.max_repairs`, `max_inference_requests` and Goal `budget.max_requests` still apply. Without an explicit cap, repeated gaps and consecutive replans without verified progress do not stop automatic repair; it continues until the Goal is met or an explicit stop condition applies. Single-operation timeouts, authorization boundaries, unknown-outcome reconciliation and user cancellation remain in effect. An explicit provider quota error stops further model grants in that run. Previously granted calls may still complete. See [remote execution](docs/dual-node.md).

`route-check` checks configuration without contacting providers. After `make build`, run `python3 -B integrations/test_native_routes.py bin/swarmctl` for 13 loopback scenarios. See [native routing](docs/model-chain.md). Use `swarmctl inspect RUN_ID` to distinguish `quota_exhausted` and `rate_limited`.
## Choose one client

Each option works independently. Configure any required client grants **before** starting the service. Keep generated grant files private. Protocol support and testing in a real host are tracked [separately](docs/release-6.md).

| Client | Entry point |
| --- | --- |
| CLI | In a second terminal at the source root, run `swarmctl submit examples/request.json --key sample-001`. Check an uncertain response with `swarmctl receipt sample-001`. |
| Swarm Studio | Run `swarmctl studio grant sample` for read-only access or append `--control` for task control. Select the generated `studio.json` in the separate macOS app. [Setup and recovery](docs/operations.md) |
| Orca Bot | Use `swarmctl orca grant sample --control` and the [MCP bridge](docs/native-demo.md). Diagnose the host binding with `--check-runtime` before enabling runs. |
| T3 Code | Configure `swarm acp --project sample --allow-runs`. Start a goal with `/new` and inspect it with `/status`. [ACP sessions](docs/acp.md) |
| Multica Agent | Use `swarmctl multica grant sample --control`, a dedicated profile and explicit workspace, issue and project bindings. Run `make demo-multica MULTICA_SOURCE=/path/to/clean/multica-v0.16.1` for an isolated assignment, rerun and mention. Requires Multica CLI 0.16.1, its matching clean checkout and PostgreSQL 17, but no other workbench. [Prerequisites and options](docs/multica.md) |

On a managed local Studio instance, [test one generation endpoint](docs/model-chain.md#单独测试一次生成) separately from the model catalog. Each explicitly confirmed test can consume quota. Both checks classify HTTP 429 as `quota_exhausted`, `rate_limited` or `limit_unspecified` using structured provider codes only, without retrying.

Use `swarmctl wait ID 900`, `swarmctl inspect ID` and `swarmctl evidence ID` to inspect the result. For a verified code delivery, review `git -C "$delivery" diff --cached` with `delivery` set to the returned path. Preserve the detached worktree until you save the changes. `swarmctl accept ID HASH` records human acceptance separately.

## Operations and development

Remote Jcode workers send model requests to the coordinator over the existing SSH channel by default. Only the coordinator needs provider URLs and API keys. Set `nodes.<name>.model_access` to `direct` to use credentials configured on the worker instead. Both modes require a live coordinator. Run `swarmctl nodes check NODE PROJECT --models` to verify access without generating a response.

Only fresh installations and same-version recovery are supported. Protocol, configuration, state and evidence must match. Keep the private instance and original repository together. For remote workers, check out the same commit on both hosts. Write tasks require an approved Git candidate channel. The coordinator verifies the parent, paths and digest before integration. See [remote validation](docs/remote-acceptance.md) and [operations](docs/operations.md).

Run `make verify` for race tests and static checks, `make acceptance` for isolated integration tests and `make release-check RELEASE_DIR=/new/output` for local packages from a clean commit with cached modules. Cross-compilation is not native execution. Most detailed guides are in Chinese.

[Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Errors](docs/error-codes.md) · [Support](SUPPORT.md) · [Changes](CHANGELOG.md) · [Roadmap](ROADMAP.md)
