# Swarm Runtime 1.1.0-rc.1

独立于工作台的本地协调服务。一个 Run 固定一个 Git 仓库、一份基线和一个有效总控。Codex 或 Claude Code 通过结构化决策驱动任务图，Jcode 在独立工作区内执行；Magpie 根据任务选择推理资源。交付的是可审查的 Git Worktree 与证据，不会自动合入业务分支。

**工作台目标**：Orca Bot、T3 Code、Multica Agent 或 [Swarm Studio](docs/studio.md) 任选其一。结果返回发起端，跨端关联可选。Studio 目前是[离线交互原型](docs/studio.html)，详见[双产品总计划](ROADMAP.md)、[Runtime 开发计划](docs/runtime-roadmap.md)和 [Studio 开发计划](docs/studio-roadmap.md)。

### 策略与运行记录

Runtime 只读取执行证据，不在任务中修改 Magpie 选路。无在途尝试时用 `swarmctl evidence RUN_ID` 输出精简 JSON。进程中不启动策略搜索、评分或回写。未来离线策略优化由独立的 [自迭代 Agent](docs/evolution.md) 完成。实现边界和待处理问题见[架构审查](docs/architecture-review.md)。

## 安装与实例

`make install` 默认在 `~/.local/bin` 生成 `swarmctl` 及 `swarm`、`swarmd`、`swarm-mcp` 入口，首次初始化后的配置默认在 `~/.local/share/swarm/config.json`。用 `swarmctl version` 核对当前命令；源码分支和已安装的版本可能不同。`swarmctl doctor` 看基础环境；`swarmctl route-check` 会启动并销毁临时策略网关，检查实际配置的路由。主网关没有 `swarm-auto` 时，前者的 `route_available` 可能为 false，以后者为准。

### 不使用模型的验收

在源码根目录先运行 `make build`。`python3 -B integrations/smoke.py` 在临时仓库和数据库中验证 CLI、HTTP、SSE、MCP、重启与去重，结束后清理。`python3 -B integrations/load.py` 测试 2/4/8/16/32 路固定命令写入。两者默认都用本仓库的 `bin/swarmctl`，可传第一个位置参数指定其他构建。脚本使用临时 HOME 和独立 Git 环境。

`make acceptance` 还会测试故障恢复、模拟交接、本机双端 Git 候选传递和三仓契约。用 `make release-check PREVIOUS=/path/to/old/swarmctl RELEASE_DIR=/new/directory` 检查升级和离线恢复，需要已缓存的 Go 依赖及支持 Demo、尚无 `session_history` 的旧构建。干净仓库从固定提交导出源码；工作区有改动或使用无 `.git` 的源码包时，只做本地预检，`local-check.json` 标为 `preflight_only=true`。详见[可靠性与回退](docs/reliability.md)及[运行包与 Demo 配套包](docs/release.md)。

### 使用真实模型的可选验收

`python3 -B integrations/live.py --execute --transfer` 使用已有模型账号，在合成仓库中验证 Codex 规划、Jcode 写入、Claude Code 接管和集成检查，保留独立测试目录和 Git 工作区。会产生实际模型用量，默认使用本仓库的 `bin/swarmctl`，可用 `--bin` 指定其他构建。

### 用自己的仓库执行

在目标 Git 仓库根目录注册一次，或让 `~/.swarm/projects/<名称>` 软链指向 Git 根目录。使用已存在的完整 Git 基线，不带入未提交修改。项目别名允许字母、数字、点、下划线和短横线，首字符须为字母或数字。

```sh
swarmctl project add myrepo "$PWD"
swarmctl project resolve myrepo
swarmctl project current
swarmctl route-check
swarmd
```

服务只监听 `127.0.0.1:8741`。另开终端使用以下命令。`--key` 是一次提交的稳定标识，网络重试沿用原值。新的需求使用新值。命令行选项写在目标正文之前。

```sh
swarmctl health
swarmctl run --project myrepo --mode local --key review-001 '只读分析入口函数和测试覆盖，给出文件路径及证据，不改文件'
swarmctl list
swarmctl inspect RUN_ID
swarmctl events RUN_ID
swarmctl wait RUN_ID 900
swarmctl artifacts RUN_ID
```

从已关联的 Git 目录或子目录启动时，可省略 `--project`。先用 `swarmctl project current` 只读核对项目别名、真实根、来源摘要与 HEAD。优先使用显式注册；否则在配置根的第一层匹配目录或软链，软链可与目标目录不同名。存在多个匹配别名时明确指定 `--project`；配置读取失败时停止自动发现。配置改动在下次启动生效。关闭 CLI 不影响 `swarmd`；前台 `swarmd` 本身不能关闭。需要无人值守时参见 `deploy/`。运行中的操作在服务停止时会被中止，运行记录保留，重启后先检查状态。

## 交付、验证和证据

`delivery` 返回集成工作区路径，变更已暂存，检查 `git -C <delivery> diff --cached`。默认保留在 `~/.codex/worktrees/swarm-<attempt>/<project>`。按原项目门禁提交和送审。交付目录是 detached HEAD，不要在保存变更前删除。临时 Worker 工作区在完成后移除；交付与集成失败现场、检查点和运行数据库保留，按实际留存要求管理。

测试命令由本机管理员在 `config.json` 配置，使用 argv 数组。HTTP API 只能引用名称。示例片段：

```json
{
  "checks": {"verify": ["python3", "-B", "verify.py"]},
  "project_checks": {"sample": ["verify"]},
  "require_checks": true,
  "actions": {"revision": ["git", "rev-parse", "HEAD"]}
}
```

`project_checks` 自动追加；`--checks verify` 可按次显式指定。`require_checks` 默认 false，未配置检查时 `ready` 只代表集成和决策验收，不能推断测试通过。对于业务代码建议设为 true 并绑定可信测试命令。检查只能在可信项目运行，工具列表、Git 路径核查和 LayerFS Host 挂载不是操作系统沙箱。不要让未受信仓库在账户环境中执行脚本。每次运行以主控实际收到的根目录 AGENTS.md、目标及追加约束为基础，子目录规范、业务门禁和调用授权仍需在目标及验证脚本中明确。

`runs/<run>/<attempt>/` 下可查看 `receipt.json`、`candidate.patch`、`review.patch`、`context.json` 等。`state.db` 用 SQLite WAL；同一个状态目录只允许一个协调器。目录包含代码、目标与运行证据，勿直接公开。以实际 SHA 和文件范围重验；测试引入新文件或改变被测内容时阻塞。自动评审补丁限制 100000 字节，超过时需拆分或人工评审。符号链接不允许指向外部或 Git 元数据。项目内嵌仓库、子模块和 LFS 需先单独适配。

## 任务图和主控切换

`swarmctl submit examples/request.json` 接受显式计划。若无 tasks，总控规划。每个 Task 的 `id` 唯一，`depends` 列出前驱，`write` 为相对文件或子树，空数组为只读；`action` 默认为 `jcode`。注册的固定命令仅可在明确提交的计划中按名称引用。依赖补丁按拓扑序只应用一次，依赖任务的进程输出也会传给后继。写范围重合时默认串行；若后一步修改依赖前一步，则必须显式指定依赖。`candidate` 相同的叶任务可竞争，集成只取每组选中结果。失败或冲突阻塞，不强行覆盖。

```sh
swarmctl run --project myrepo --commander claude-code '目标'
swarmctl switch RUN_ID claude-code
swarmctl message RUN_ID '追加约束：保持旧接口'
swarmctl pause RUN_ID
swarmctl resume RUN_ID
swarmctl cancel RUN_ID
swarmctl retry RUN_ID TASK_ID
swarmctl recover RUN_ID ATTEMPT_ID
```

- `switch` 冻结派工，递增代次，等待在途任务交付，新引擎确认交接后继续；失败保持暂停。自动决策使用独立的 `codex exec` 或 `claude -p` 调用，持久化任务事实，不依赖私有对话历史。`message` 在步骤边界从原基线生成新计划，旧产物保留但不会自动沿用。`manual` 总控要求显式任务，通过 `select RUN_ID TASK_ID` 选择候选，通过 `approve RUN_ID '证据说明'` 确认已验收。
- `pause` 等正在运行的步骤收尾；`cancel` 终止本机进程组。远端断开不能证明进程已退出，进入 `unknown` 时用 `recover` 查询原始回执。只有人工核实原尝试不再运行且无未确认副作用后，才可用 `reconcile RUN_ID ATTEMPT_ID confirmed-inactive` 和显式 `retry`。没有自动重发外部动作。重启会采信已落盘的匹配回执，没有回执则阻塞。
- `max_run_seconds` 是绝对时限，暂停也计时。`max_attempts` 覆盖规划、交接、执行、集成和复审；`max_inference_requests` 统计本地 Jcode 请求并为远端模型任务预留 4 个请求。它不含总控或网关内部的分类、供应商重试，也不是费用上限。要对总费用进行强限制，需在获授权的供应商或网关侧另设额度。

## 路由

运行时以 `examples/routing.json` 为独立路由策略。每次启动在私有目录创建临时 Magpie 实例，检测上游可见模型、配置意图与 `effort=auto`、`stays=turn`。策略由任务描述决定，不按角色选强度。Jcode 使用临时 profile，明确支持 reasoning effort。当前总控沿用各自 CLI 的配置。不要把 `requested_effort` 当成模型实际档位。能够唯一匹配请求 ID 时补全出口信息，无法归因就写 `unknown`；成本只是可归因请求的估算。

隔离策略适用于允许本机直连的上游。已有正式路由组时移除 `isolated_routing`，将 `group` 指向该组；需要网关认证时由服务环境注入 `SWARM_MAGPIE_KEY`，不写进命令行或配置。`auto` 工作区在没安装 LayerFS 时选 Git；已安装但初始化失败会阻塞，避免静默失去隔离。设置 `workspace: git` 可明确指定 Git 后端。

## 源码与构建

Go 1.26+、Git、macOS arm64 或 Linux amd64；SQLite 驱动为纯 Go。`make verify`、`make build`、`make linux`、`make smoke`。带 LayerFS 时运行 `SWARM_TEST_LAYERFS=1 go test -race ./...`。`make install` 仅用于尚未安装的机器。首次运行 `swarmctl init --routing examples/routing.json`；默认不覆盖已有配置。`SWARM_HOME` 和 `SWARM_ADDR` 可选择隔离实例。更多见 [接入与运维](docs/operations.md)、[验收记录](docs/verification.md)。
