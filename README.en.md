# Swarm Runtime 4.0.0-alpha.1

[简体中文](README.md) · English · [Architecture](#architecture) · [Clients](#choose-one-client) · [Release evidence](docs/release-4-evidence.md) · [Apache 2.0](LICENSE)

Give Swarm a goal, a set of files it may change and checks it must pass. It returns a Git worktree with staged changes, check results and a patch digest. You decide whether to accept, merge or release the work.

Swarm runs as a standalone Go service with a CLI. Codex plans and reviews the work, Jcode runs independent tasks in parallel, and Magpie selects reasoning effort per turn. The default policy is L3 with strict checks.

**Alpha availability:** The demo below needs no model account. Model-backed delivery requires a classification receipt from Magpie. Version `0.1.7325` did not pass the [isolated replay](docs/model-chain.md#单独检查-magpie).

## Five-minute demo

Run these commands at the root of the source revision containing this README. You need Git, Make, Go 1.26.12 or newer and Python 3.11 or newer. The first build needs a populated Go module cache or access to download dependencies. This is a `swarm/4` development candidate. Use the scripts from the same checkout as the binary; `@latest` may differ.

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

[Diagram source](docs/diagrams/swarm-architecture.en.mmd) · [Go packages and client example](docs/runtime-packages.md) · [Protocol schema](docs/swarm-4-schema.json)

One coordinator owns scheduling, grants, SQLite state, receipts and delivery. Clients use the public interfaces. They do not read the database or schedule workers themselves. A run targets one Git repository. Git worktrees isolate tasks by default; optional LayerFS isolation needs separate validation. Integration still produces a Git worktree.

## From goal to delivery

![Validation, parallel execution, review, bounded repair, decisions and delivery](docs/diagrams/rendered/swarm-execution-flow.en.svg)

[Diagram source](docs/diagrams/swarm-execution-flow.en.mmd) · [Goal policy](docs/goal-contract.md) · [Receipts and events](docs/turns.md)

The coordinator pins the baseline and grant, records attempts against a revision and checks the integrated result. A failed check can lead to a bounded repair. A decision pauses affected work. A lost response calls for a receipt lookup with the original key, not a new submission. Closing a client does not cancel a run. The coordinator must stay online.

## Configure a model-backed project

This path uses model quota. Start with a trusted, disposable Git repository. For the [sample request](examples/request.json), commit only [verify.py](docs/sample-output/verify.py) at the repository root. Leave `double.py` and `square.py` for the workers. This is a separate exercise from the interval demo.

1. Set `SWARM_HOME` to a new or empty directory outside the repository and `SWARM_ADDR` to a free loopback address such as `127.0.0.1:8741`. Use the same values in both terminals. Run `swarmctl init --project /absolute/path/to/demo --name sample`, then `swarmctl project resolve sample`. For an existing instance use `swarmctl project add sample /absolute/path/to/demo` instead of `init`. Both commands check the project name, Git root, committed HEAD and instance location before saving the registration. If validation fails, correct the input and retry. Discovery by directory name or symlink does not grant access. Grants bind the resolved root, origin and baseline.
2. Merge the fields below into the generated `$SWARM_HOME/config.json`. Retain the other settings. The check runs project code; a file scope is not an OS sandbox.
3. Configure the two Magpie groups below, then run `swarmctl doctor` and `swarmctl route-check`. Resolve missing tools and unverified bindings before submitting work. Start `swarmctl serve` and keep it running.

```json
{
  "checks": {"verify": ["python3", "-B", "verify.py"]},
  "project_checks": {"sample": ["verify"]},
  "require_checks": true
}
```

| Agent | Magpie group | Fixed model |
| --- | --- | --- |
| Codex controller | `group/swarm-controller` | `openai/gpt-6.3-astra` |
| Jcode workers | `group/swarm-worker` | `deepseek/deepseek-flash` |

Both use `classifier=jevgo/jev-latest`, `effort=auto`, `stays=turn` and `routing=order`. The classifier selects effort, not the model. There is no cross-model fallback. An explicit quota exhaustion stops work. Unknown effective effort stays unknown.

Check `magpie provider fallback <id>` for `openai`, `deepseek` and `jevgo` without specifying a target. Each provider must explicitly report no fallback. The controller requires `errors=pass` on the dedicated Magpie `openai` provider. Inspect it with `magpie provider openai`. Runtime rejects model tasks if the setting cannot be verified and never changes your provider. A generic HTTP 429 does not establish whether quota or rate limits were reached. See the [isolated comparison](docs/model-chain.md#总控额度与限流对照).

**Check your gateway before submitting a model task.** `route-check` verifies configuration only. After installation run `swarmctl gateway-check` from any directory, even before `init`. It runs an isolated replay, not an authorization for a running service. Run `python3 -I -B gateway_check.py` from the extracted package, or `python3 -I -B integrations/gateway_check.py` from source. Only Python 3.11+ and Magpie are required. The 24 loopback cases cover four normal levels per group plus 503, empty, invalid and out-of-range classifications with streaming on and off. Hold model tasks on failure. See [observations and error codes](docs/model-chain.md#单独检查-magpie).

Running `swarmctl gateway-check --configured` blocks new model requests for this instance, including the next request in an existing session. The block survives failure, interruption and restart. Fix the gateway and rerun the command on the same instance. Only a complete successful replay with unchanged service identity clears the block. For a diagnostic without state changes, use `swarmctl gateway-check` without flags.

For a blocked model call, check `model_failure` in `swarmctl inspect RUN_ID` or in the originating T3, Orca or Multica session. `classification_unverified` means the classifier receipt is missing. `quota_exhausted` requires restored quota; `rate_limited` means wait for the rate limit to clear. Check the existing Run before retrying.

Magpie `0.1.7365` varied outgoing effort but omitted `X-Magpie-Classifier-Status` on both routes and generated after classifier failures. Runtime stops with `classification_unverified`, so model delivery remains blocked on this build. Outgoing effort does not prove effective effort. Live acceptance requires a fresh [gateway check](docs/stability-gate.md#本机网关检查), including a normal control, [24 classifier probes](docs/model-chain.md#单独检查-magpie) covering malformed answers and outages in both streaming and non-streaming requests, [all seven fault checks](docs/model-chain.md#正式模型验收前的故障检查) and two distinct HTTP 429 tests. Each quota or rate limit must stop after one controller request and report the correct cause.

## Choose one client

Each option works independently. Configure any required client grants **before** starting the service. Keep generated grant files private. Protocol support and testing in a real host are tracked [separately](docs/release-4.md).

| Client | Entry point |
| --- | --- |
| CLI | In a second terminal at the source root, run `swarmctl submit examples/request.json --key sample-001`. Check an uncertain response with `swarmctl receipt sample-001`. |
| Swarm Studio | Run `swarmctl studio grant sample` for read-only access or append `--control` for task control. Select the generated `studio.json` in the separate macOS app. [Setup and recovery](docs/operations.md) |
| Orca Bot | Use `swarmctl orca grant sample --control` and the [MCP bridge](docs/native-demo.md). Diagnose the host binding with `--check-runtime` before enabling runs. |
| T3 Code | Configure `swarm acp --project sample --allow-runs`. Start a goal with `/new` and inspect it with `/status`. [ACP sessions](docs/acp.md) |
| Multica Agent | Use `swarmctl multica grant sample --control`, a dedicated profile and explicit workspace, issue and project bindings. Run `make demo-multica MULTICA_SOURCE=/path/to/clean/multica-v0.16.1` for an isolated assignment, rerun and mention. Requires Multica CLI 0.16.1, its matching clean checkout and PostgreSQL 17, but no other workbench. [Prerequisites and options](docs/multica.md) |

Use `swarmctl wait ID 900`, `swarmctl inspect ID` and `swarmctl evidence ID` to inspect the result. For a verified code delivery, review `git -C "$delivery" diff --cached` with `delivery` set to the returned path. Preserve the detached worktree until you save the changes. `swarmctl accept ID HASH` records human acceptance separately.

## Operations and development

Only fresh installations and same-version recovery are supported. Protocol, configuration, state and evidence must match. Keep the private instance and original repository together. For remote workers, check out the same commit on both hosts. Write tasks require an approved Git candidate channel. The coordinator verifies the parent, paths and digest before integration. See [remote validation](docs/remote-acceptance.md) and [operations](docs/operations.md).

Run `make verify` for race tests and static checks, `make acceptance` for isolated integration tests and `make release-check RELEASE_DIR=/new/output` for local packages from a clean commit with cached modules. Cross-compilation is not native execution. Most detailed guides are in Chinese.

[Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Errors](docs/error-codes.md) · [Support](SUPPORT.md) · [Changes](CHANGELOG.md) · [Roadmap](ROADMAP.md)
