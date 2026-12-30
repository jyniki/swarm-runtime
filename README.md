# Swarm Runtime 4.0.0-alpha.8

[![Offline verification](https://github.com/jyniki/swarm-runtime/actions/workflows/verify.yml/badge.svg)](https://github.com/jyniki/swarm-runtime/actions/workflows/verify.yml) [![Security checks](https://github.com/jyniki/swarm-runtime/actions/workflows/security.yml/badge.svg)](https://github.com/jyniki/swarm-runtime/actions/workflows/security.yml) [![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

简体中文 · [English](README.en.md) · [架构](#架构) · [接入工作台](#新建受控实例) · [验收范围](docs/release-6.md) · [路线图](ROADMAP.md)

给出目标、允许修改的文件和验收检查，拿回一个带暂存变更、检查结果和补丁摘要的 Git Worktree。Runtime 是独立的 Go 服务与 CLI，默认 L3 + Strict。Codex 规划，Jcode 并行，Runtime 在本机按任务逐轮选择推理强度。人工验收、合并和发布是独立操作。

**当前范围**：下面的 Demo 无需模型账号。原生路由支持本机模拟回放；真实交付另需验证供应商的模型、协议和可用额度。

## 五分钟试用

在本 README 所在的源码版本根目录执行。需要 Git、Make、Go 1.26.12+ 和 Python 3.11+。首次构建需要下载 Go 依赖或已准备好模块缓存。当前是 `swarm/6` 开发候选，别用 `@latest` 或其他版本的脚本混跑。

```sh
make build
bin/swarmctl version
trial=$(mktemp -d)
python3 -B integrations/quickstart.py --bin bin/swarmctl --output "$trial/result"
python3 -B integrations/quickstart.py --verify "$trial/result"
```

无需工作台、模型账号或额度。真实 Runtime 在临时仓库里并行执行两个固定动作，分别实现区间规范化和 JSON 序列化。看到 `"models": "synthetic"` 和 `"counts": [1, 2, 1]` 表示 1 个 Run、2 个并行 Worker、1 次集成。最后一行应输出 `3 checks passed`。

`--output` 只写新目录，保留 `delivery.patch`、`evidence.json` 和 `verify.py`。临时服务退出后仍可重复运行 `--verify`。它在独立 Git 索引中应用补丁，按本版本样例核对文件和检查，不修改导出目录。它只验证此合成样例的一致性，不证明来源或真实模型可用。[从同批次压缩包试用](docs/release.md#在独立目录试运行)。

想先试会话恢复，可以单独运行 `make demo-acp`，无需安装 T3。已安装 T3 Code CLI 时，运行 `make demo-t3`，脚本会在独立目录启动并重启临时 T3 服务，然后从原线程查询。两个入口任选其一。看到 `"restored": true` 和 `"counts": [1, 1, 1]` 表示恢复后仍只有一个 Run、一次固定验证任务和一次集成，结果待人工审查。详见 [ACP 与 T3 试用](docs/acp.md#直接复验)。

## 产品能力

Swarm Runtime 把一个明确目标推进到可复核的代码交付。用户提供项目、目标范围、不可破坏项和验收检查，Runtime 负责识别项目基线、规划任务、并行执行、集成验证、持续返工、记录证据并交付 Git Worktree。工作台只负责发起请求和展示结果，不能绕过 Runtime 直接派工。

|能力|行为|结果|
|---|---|---|
|目标驱动执行|Project → Goal → Run → Revision → Task → Attempt|每个目标有明确范围、基线、权限和终点|
|Codex 总控|调查、规划、集成、评审和重规划|一个 Run 只有一个有效总控|
|Jcode 并行|按文件和任务范围并行开发、测试和修复|独立 Worktree 隔离，结果带回执|
|内置 ModelKit|按任务判档，按模型前缀映射，适配 Responses、Chat Completions 和 DeepSeek Messages|分别记录发送值、正文声明、推理用量和生效回执|
|自主修复|集成失败、检查失败或评审拒绝时持续修复与重规划|默认不设返工次数上限，不因重复缺口或暂时没有进展自动停止|
|证据交付|检查结果、交付哈希、回执、事件和审查意见绑定到目标修订|可以复核“改了什么、为什么完成、依据是什么”|
|恢复与幂等|断线、重启、响应丢失和重复键按原操作核销|不因重连自动重复派工或重复收费|
|多工作台|CLI、Studio、Orca、T3、Multica 平级接入|任选一个入口使用，不要求其他工作台在线|

## 架构

下面是当前 `swarm/6` 的实际组件边界。Runtime 是唯一执行和状态事实来源，Studio、Orca、T3、Multica 通过公开接入协议访问它。

![Swarm Runtime 架构图](docs/diagrams/rendered/swarm-architecture.svg)

[查看架构图 Mermaid 源图](docs/diagrams/swarm-architecture.mmd)

关键边界：工作台不直读 SQLite，不直接调用 Git、SSH 或模型，不创建第二个调度器。Runtime 只接受当前协议、当前实例和显式授权。项目名或软链只用于发现，真实根、来源和 Git 基线才用于身份匹配。

## 一次目标的执行流程

![Swarm Runtime 目标执行流程图](docs/diagrams/rendered/swarm-execution-flow.svg)

[查看执行流程 Mermaid 源图](docs/diagrams/swarm-execution-flow.mmd)

成功条件是“已验证且已交付 Worktree”。人工验收、合并和发布分别记录，不能由模型回答或单个 `verified` 字段替代。结果未知时只允许按原幂等键查询，不自动重发。

## 技术实现

- **执行核心**：Go 单协调器和 SQLite。目标、任务、尝试、事件、回执和证据在同一状态域中持久化。
- **隔离方式**：先用 Git Worktree 建立可靠基线，LayerFS 只在通过独立验收后作为并行隔离层，最终仍回到 Git Worktree 集成交付。
- **Agent 绑定**：Codex 负责规划和评审，Jcode 负责并行文件任务，Runtime 集成并验证变更。Runtime 按实例绑定 Provider 与 Model，按 Task 判定每轮推理强度，不按意图换模，不跨模型静默回退。
- **授权模型**：项目、真实根、来源、基线、客户端类型和动作权限共同决定可见范围。只读、控制、侧问和交付权限分开授予。
- **恢复模型**：事件游标、原操作回执、尝试租约和策略指纹用于断线、重启、迟到回执和重复请求核销。
- **协议边界**：HTTP/SSE 面向 Studio 和脚本，ACP 面向 T3，MCP 面向 Orca，Multica 使用独立 Profile。所有入口最终调用同一 Runtime Engine。

当前版本只支持 `swarm/6`，不迁移旧状态，不覆盖旧实例。代码结构和 Go 管理客户端示例见[包与职责](docs/runtime-packages.md)，对话与回执见 [`docs/turns.md`](docs/turns.md)，发布和限制见 [`docs/release-6.md`](docs/release-6.md)。

## 安装与 Studio 试用

已授权的本机实例可[按通道测试一次生成](docs/model-chain.md#单独测试一次生成)。仅手动确认时调用所选模型，可能消耗额度。

**已有本版平台包**：先核对归档来源和 SHA-256，解压后进入 `swarm-runtime`。只想试用可直接执行 `./bin/swarmctl version`。要将四个入口安装到独立目录，只需 Python 3.11+，无需 Go 或 Make：

```sh
python3 -I -B install.py install --bin "$HOME/.local/opt/swarm/current-build/bin"
"$HOME/.local/opt/swarm/current-build/bin/swarmctl" version
```

卸载前先停止使用这套命令的服务，然后在原包内运行 `python3 -I -B install.py uninstall --bin "$HOME/.local/opt/swarm/current-build/bin"`。详见[平台包安装和重装](docs/INSTALL.md)。

**从源码安装**：建议给本次构建单独的目录：

```sh
make install BIN="$HOME/.local/opt/swarm/current-build/bin"
export PATH="$HOME/.local/opt/swarm/current-build/bin:$PATH"
swarmctl version
```

省略 `BIN` 时默认使用 `~/.local/bin`。目标目录本身不能是软链。`swarmctl`、`swarm`、`swarmd`、`swarm-mcp` 任一名称已占用（包括失效软链）即拒绝安装；请改用新目录，不要覆盖已有命令。安装不创建实例、不启动服务。`go install ./cmd/swarmctl` 仅安装 `swarmctl`，使用独立的 `GOBIN` 避免替换已有程序。

**卸载源码安装的命令**：先停止使用该目录的服务，回到同一份源码，显式指定原安装目录：

```sh
make uninstall BIN="$HOME/.local/opt/swarm/current-build/bin"
```

`make install` 在同一目录独占创建 `.swarm-install.json`。卸载只移除与记录一致的程序、三个别名和该记录，保留目录、其他文件、实例与交付 Worktree。默认安装也要明确传入 `BIN="$HOME/.local/bin"`。程序或别名被替换、记录缺失、目录是软链时停止。不要在安装或卸载时并发修改目录；若提示 `preserved files`，请先核对提示目录中的保留文件。同版重装可再次使用上面的安装命令。此流程不接管 `go install`、仅解压的目录或无记录的旧安装。

源码开发时，`make build` 生成 `bin/swarmctl` 及同目录别名；下文命令假定其在 PATH。`make linux darwin` 使用相同构建参数生成 Linux amd64 与 macOS arm64 两个程序。日常按范围运行 `make test-core`、`make test-adapters` 或 `make test-release`；`make acceptance` 串联三组完整验收，均使用隔离实例、临时仓库和合成上游。验证发布包请按[源码重建和原生复验](docs/release.md#复验同一批成品)核对两个程序及原始归档。试用独立的 macOS Studio 客户端：

```sh
python3 -B integrations/studio_demo.py --bin bin/swarmctl
```

首行 JSON 的 `home` 为临时实例目录。在另一终端运行 `SWARM_HOME=该目录 "/path/to/Swarm Studio.app/Contents/MacOS/SwarmStudio"`。连接后提交“区间规范化与序列化”。两条固定动作真实写文件并运行检查，不调用模型。脚本结束会移除该临时实例和合成交付，不要在这里放真实文件。

Studio 显示「待连接」时，可在「连接管理」选择上述临时目录里的 `studio.json`。这个文件由 Runtime 授权时生成，包含客户端令牌，不要上传或提交。缺文件、连错实例和模型不可用是三个不同阶段的问题，见[连接排查](docs/operations.md#连接排查)。

为可信 Git 仓库新建本机实例，可在配套 Studio 选择「设置本机项目」，也可用 [`swarmctl studio setup`](docs/operations.md#新建本机工作区)。先预览真实目录、提交和授权范围，确认后才写入新目录并监听回环地址。默认只读，创建实例不会自动提交任务。

## 新建受控实例

[适配契约](docs/adapter-contract.md)区分四个概念：

|概念|决定什么|示例|
|---|---|---|
|Agent|谁做决策或执行任务|Codex 规划和评审，Jcode 并行执行|
|Provider|模型名的供应商前缀，与端点地址分开|`deepseek/worker` 中的 `deepseek`|
|Model|每个通道固定使用的生成模型|`providers.controller_model` 和 `providers.worker_model`|
|Task|当前轮的推理目标|按范围、依赖和验收要求判档|

原生路由直接连接两个服务。`swarmctl init` 后，将下面的 `providers` 合并到 `$SWARM_HOME/config.json`，保留初始化生成的其他字段。同时替换两个地址和两个模型名。`native/8` 要求显式指定 `供应商/模型ID`，以下仅为示例。总控使用 Responses。Jcode 可独立选择 Responses、Chat Completions 或 DeepSeek Messages。使用模型服务商或网关提供的 API Key，无需向 Swarm 申请密钥。`SWARM_CONTROLLER_KEY` 和 `SWARM_WORKER_KEY` 是 Runtime 进程分别传入总控和执行端 API Key 的环境变量名。若同一服务的同一把 Key 有权调用两端模型和接口，两个变量可以使用相同的值。不要把密钥写入 JSON。已配置官方环境变量时，可以在 `route-check`、`doctor` 和 `serve` 中[按通道选择变量名](docs/model-chain.md#原生-cli-选择官方变量)，无需复制 API Key。

`route-check` 与 `doctor` 分别用 `missing_key` 和 `invalid_key` 表示未提供和格式不接受。请使用独立的服务商 API Key，勿填占位值或登录令牌。[输入规则和诊断](docs/model-chain.md#预检诊断与冷启动复验)。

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

下面的 `sample` 与快速试用是两个不同样例。先在独立 Git 仓库的根目录提交 [verify.py](docs/sample-output/verify.py)，保留 `double.py`、`square.py` 供 Worker 创建。为 `SWARM_HOME` 选择仓库外的新目录或空目录，跨版数据不转换、不覆盖。多实例还须单独设置 `SWARM_ADDR=127.0.0.1:端口`，同一实例的各进程使用相同的值。

```sh
swarmctl init --project /absolute/path/to/demo --name sample
swarmctl project resolve sample
# 此时配置上面的 providers、服务密钥及下方项目检查
swarmctl doctor
swarmctl route-check
```

`init --project` 和 `project add` 在写入前核对项目名、Git 根目录、当前提交和实例位置。项目校验被拒时可以直接纠正后重试。已有实例用 `swarmctl project add sample /absolute/path/to/demo`，不要重新初始化。可按项目名从 `~/.swarm/projects` 一级目录或软链发现项目，但授权绑定真实根、来源与提交。按照[检查配置](#交付验证和证据)合并字段后，任选入口。真实模型任务需要已配置的 Codex、Jcode 和两个模型端点，会消耗推理额度。

- CLI：运行 `swarmctl serve`，在同一实例环境的另一终端执行 `swarmctl run --project sample --mode local --key task-001 --autonomy L3 --scope double.py,square.py --protected verify.py '按 verify.py 实现 double 和 square'`。仅分析可用 `--autonomy L0`。也可 `swarmctl submit examples/request.json --key task-002`。
- Studio：启动服务前执行 `swarmctl studio grant sample --control`，客户端只读 `studio.json`。省略 `--control` 即只读。首次授权明确追加 `--questions` 才开放受限侧问，合成实例禁用。默认只在本机执行；明确授权混合 Worker 时使用 `swarmctl studio grant sample --control --mode hybrid`，见[节点与授权](docs/operations.md)。仅需当前 `swarm/6` 服务，不依赖其他工作台。
- Orca：启动服务前执行 `swarmctl orca grant sample --control`，为专用 Bot 配置 `swarmctl orca-mcp --bot UUID --project sample --allow-runs`。在 Bot 聊天内用 `--check-runtime` 替换 `--allow-runs` 做[只读连接诊断](docs/native-demo.md#原生-goal-连接诊断)。每次调用重新核验宿主聊天，不接收手填聊天 ID。`goal_start` 需目标和稳定键，`goal_status` 只查询。
- T3：通过 `swarm acp --project sample --allow-runs` 和原生许可发起 `/new 目标`，`/status` 查看交付。
- Multica：`swarmctl multica grant sample --control` 后，使用独立 Profile 与 `multica.json`；绑定具体工作区、项目、Issue、受信目标、写范围和预算。单独试用：`make demo-multica MULTICA_SOURCE=/path/to/clean/multica-v0.16.1`。见[依赖及验收范围](docs/multica.md)和 [Goal 授权样例](integrations/multica/goal_probe.py)。

每个客户端可在同一实例按项目分别授权。用 `swarmctl project discover` 查看配置目录中的一级目录和软链；发现不授予权限。对应客户端重复执行 `grant` 可追加其他项目，同一项目不覆盖。启动或重启服务后生效。凭据和状态均在本机私有目录；不要把 `api.token` 交给渲染层。`serve` 独立于窗口，需要保持在线。`deploy/` 提供服务模板，关机续跑另验。

远端 Jcode 默认通过 SSH 将模型请求交给总控，节点无需配置 Provider 或 API Key。需要节点独立调用供应商时，显式设置 `nodes.<节点名>.model_access` 为 `direct`。两种模式都需要总控在线。详见[双机配置](docs/dual-node.md#模型接入方式)。

## 交付、验证和证据

`swarmctl evidence ID` 按请求列出 [ModelKit 推理证据](docs/model-chain.md#观测边界)。例如，`medium` 任务使用 `deepseek/` 模型时，总控和 Worker 都发送 `high`；使用 `openai/` 或其他兼容服务则发送 `medium`。`reasoning_tokens` 区分明确的零和未报告的 `null`。`verification` 区分服务声明、已观测推理用量、仅已请求、冲突、明确不支持及无法核实发送。服务声明和用量不证明模型内部档位。使用 `swarmctl evidence ID --summary` 查看分组统计。`swarmctl calibrate worker` 默认只读，追加 `--confirm` 才会逐档消耗额度做[短文本校准](docs/model-chain.md#校准和复核)。

`swarmctl inspect ID` 的 `delivery` 字段返回集成工作区路径，变更已暂存，检查 `git -C <delivery> diff --cached`。默认保留在 `~/.codex/worktrees/swarm-<attempt>/<project>`。按原项目门禁提交和送审。交付目录是 detached HEAD，不要在保存变更前删除。临时 Worker 工作区在完成后移除；交付与集成失败现场、检查点和运行数据库保留，按实际留存要求管理。

测试命令由本机管理员在 `config.json` 配置，使用 argv 数组。HTTP API 只能引用名称。示例片段：

```json
{
  "checks": {"verify": ["python3", "-B", "verify.py"]},
  "project_checks": {"sample": ["verify"]},
  "require_checks": true,
  "actions": {"revision": ["git", "rev-parse", "HEAD"]}
}
```

`project_checks` 自动追加。代码交付至少有一个已注册检查，支持 `policy.criteria` 和 `criterion_checks`。多项总控审查需逐项引用已绑定的检查。只读报告单独交付。仅对可信合成项目运行命令，文件范围校验不是操作系统沙箱。

`inspect ID`、`events ID`、`wait ID 900`、`artifacts ID` 和 `evidence ID` 分别读取快照、事件、停点、交付和推理证据。`decide ID 决策ID approve|reject` 处理必要决策；`accept ID 交付哈希` 另记人工验收。`pause`、`resume`、`cancel` 和 `message` 均针对指定 Run。结果未知先以原键核实，不重复提交；`recover ID ATTEMPT` 取远端原回执。仅在人工确认没有副作用时使用 `reconcile ID ATTEMPT confirmed-inactive`。

新建实例默认不设总时长、尝试、返工、模型调用或追问次数上限。用户明确设置的 `max_run_seconds`、`max_attempts`、Goal 的 `budget.max_repairs` 或 `max_inference_requests` 仍然生效；Goal 的 `budget.max_requests` 在同一目标的多次 Run 间累计。未设置时只记录次数，不把重复缺口或连续没有新进展作为停止条件；自动返工会继续到目标达标或遇到明确的停止条件。服务商明确报告额度耗尽后，停止该 Run 的新模型请求。单次操作超时、授权边界、未知结果核销及用户取消仍按各自规则处理。当前契约不接受金额预算字段。

## 验证和发布

创建实例前可用 [`swarmctl studio test-model`](docs/model-chain.md) 单独验证一个服务。需明确确认一次短生成，可能消耗额度，无需配置另一端。

`swarmctl route-check` 只检查端点、模型名、协议和密钥配置，不发模型请求。`swarmctl doctor` 还会检查所需工具。运行 `make build` 后，用 `python3 -B integrations/test_native_routes.py bin/swarmctl` 在临时 Git 项目中验证两条路径的模拟场景。

`integrations/live.py --execute` 产生的 `models: configured` 只表示使用已配置的服务。即使任务通过，也要另核服务端记录才能确认真实模型来源。

真实模型验收前，运行 `python3 -B integrations/live.py --preflight`，一次检查本机工具、双通道配置和缺失的环境变量。已有 Studio 导出文件可追加 `--providers /absolute/path/to/providers.json`，无需复制到默认目录。[离线预检](docs/model-chain.md#真实模型验收前的离线预检)不请求模型、不派工。

任务受阻时，用 `swarmctl inspect RUN_ID` 查看 `model_failure`。`quota_exhausted` 表示额度耗尽；`rate_limited` 表示限流。查看[原生路由和证据](docs/model-chain.md)。
[目标语义](docs/goal-contract.md) · [操作接口](docs/operations.md) · [错误码](docs/error-codes.md) · [Agent 与模型契约](docs/adapter-contract.md) · [swarm/6 Schema](docs/swarm-6-schema.json) · [历史验收证据](docs/release-evidence.md) · [远端同版验收](docs/remote-acceptance.md) · [产品化路线](docs/productization.md) · [贡献指南](CONTRIBUTING.md)

[安全边界与威胁模型](SECURITY.md#威胁模型与验证) · [各入口放行范围](docs/release-6.md) · [T3 会话恢复](docs/acp.md)

[原生路由](docs/model-chain.md) · [工作区隔离](docs/layerfs.md) · [候选包](docs/release.md) · [Studio 路线](docs/studio-roadmap.md)。`make release-check RELEASE_DIR=/new/output` 要求使用干净提交和新目录。
