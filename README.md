# Swarm Runtime 3.0.0-dev

独立的 Go 执行服务与 CLI。Codex 规划、Jcode 并行、Magpie 按轮处理推理强度。默认 L3 + Strict，交付已验证的 Git Worktree，不自动合并或发布。[当前发布记录](docs/release-3.md) · [当前对话契约和验证范围](docs/turns.md) · [旧版历史记录](docs/acceptance-v2.md) · [总计划](ROADMAP.md) · [目标语义](docs/goal-contract.md) · [操作接口](docs/operations.md)。

## 产品能力

Swarm Runtime 把一个明确目标推进到可复核的代码交付。用户提供项目、目标范围、不可破坏项和验收检查，Runtime 负责识别项目基线、规划任务、并行执行、集成验证、有限返工、记录证据并交付 Git Worktree。工作台只负责发起请求和展示结果，不能绕过 Runtime 直接派工。

|能力|行为|结果|
|---|---|---|
|目标驱动执行|Project → Goal → Run → Revision → Task → Attempt|每个目标有明确范围、基线、权限和终点|
|Codex 总控|调查、规划、集成、评审和重规划|一个 Run 只有一个有效总控|
|Jcode 并行|按文件和任务范围并行开发、测试和修复|独立 Worktree 隔离，结果带回执|
|Magpie 路由|固定总控/Worker 模型组，Jev 按当前轮次选择推理强度|请求档位、建议档位、出口和生效档位分开记录|
|自主修复|集成失败、检查失败或评审拒绝时有限重规划|普通失败不会直接丢失整个 Run，预算或无进展时停止|
|证据交付|检查结果、交付哈希、回执、事件和审查意见绑定到目标修订|可以复核“改了什么、为什么完成、依据是什么”|
|恢复与幂等|断线、重启、响应丢失和重复键按原操作核销|不因重连自动重复派工或重复收费|
|多工作台|CLI、Studio、Orca、T3、Multica 平级接入|任选一个入口使用，不要求其他工作台在线|

## 架构

下面是当前 `swarm/3` 的实际组件边界。Runtime 是唯一执行和状态事实来源，Studio、Orca、T3、Multica 通过公开接入协议访问它。

```mermaid
flowchart LR
    subgraph Clients[工作台与接入端]
        CLI[swarmctl CLI]
        Studio[Swarm Studio]
        Orca[Orca Bot / MCP]
        T3[T3 Code / ACP]
        Multica[Multica Agent]
    end

    subgraph Runtime[Swarm Runtime · Go · swarm/3]
        API[HTTP / SSE / ACP / MCP]
        Auth[项目身份与授权]
        Engine[单协调器 Engine]
        Goal[Goal / Run / Revision]
        Scheduler[任务图与并行调度]
        Recovery[回执核销与恢复]
        Evidence[证据、审查与交付]
        Store[(SQLite 状态库)]
        Worktree[(Git Worktree)]
        LayerFS[(LayerFS 可选隔离层)]
    end

    subgraph Models[模型执行链]
        Magpie[Magpie + Jev]
        Controller[Codex Controller<br/>group/swarm-controller<br/>openai/gpt-6.3-astra]
        Worker[Jcode Workers<br/>group/swarm-worker<br/>deepseek/deepseek-flash]
    end

    CLI --> API
    Studio --> API
    Orca --> API
    T3 --> API
    Multica --> API
    API --> Auth --> Engine
    Engine --> Goal
    Engine --> Scheduler
    Engine --> Recovery
    Engine --> Evidence
    Goal --> Store
    Recovery --> Store
    Evidence --> Store
    Scheduler --> Worktree
    Scheduler -. parallel isolation .-> LayerFS
    Engine --> Magpie
    Magpie --> Controller
    Magpie --> Worker
    Controller --> Engine
    Worker --> Scheduler
```

关键边界：工作台不直读 SQLite，不直接调用 Git、SSH 或模型，不创建第二个调度器。Runtime 只接受当前协议、当前实例和显式授权。项目名或软链只用于发现，真实根、来源和 Git 基线才用于身份匹配。

## 一次目标的执行流程

```mermaid
flowchart TD
    A[用户提交目标] --> B[解析项目身份与 Git 基线]
    B --> C{协议、授权、路由和检查是否通过}
    C -- 否 --> X[返回诊断<br/>零业务读写、零派工、零推理]
    C -- 是 --> D[创建 Goal 与 Run<br/>固定当前修订和授权快照]
    D --> E[Codex 调查与规划]
    E --> F[Jcode 按任务和文件范围并行执行]
    F --> G[集成 Worktree]
    G --> H[运行注册检查与证据核验]
    H --> I{Goal Judge}
    I -- 达标 --> J[生成交付哈希与 Worktree]
    I -- 缺口且有预算 --> K[创建修订并有限重规划]
    K --> F
    I -- 必须由用户决定 --> L[Decision Inbox<br/>暂停相关依赖，其他任务继续]
    L --> M{用户决定}
    M -- 批准 --> G
    M -- 拒绝 --> K
    I -- 结果未知或预算耗尽 --> N[blocked\n保留现场，等待核销]
    J --> O[工作台读取回执、证据和交付]
```

成功条件是“已验证且已交付 Worktree”。人工验收、合并和发布分别记录，不能由模型回答或单个 `verified` 字段替代。结果未知时只允许按原幂等键查询，不自动重发。

## 技术实现

- **执行核心**：Go 单协调器和 SQLite。目标、任务、尝试、事件、回执和证据在同一状态域中持久化。
- **隔离方式**：先用 Git Worktree 建立可靠基线，LayerFS 只在通过独立验收后作为并行隔离层，最终仍回到 Git Worktree 集成交付。
- **模型分工**：Codex 负责规划、集成和评审，Jcode 负责并行文件任务。Magpie 只负责固定模型组和每轮推理强度，不按意图换模，不跨模型静默回退。
- **授权模型**：项目、真实根、来源、基线、客户端类型和动作权限共同决定可见范围。只读、控制、侧问和交付权限分开授予。
- **恢复模型**：事件游标、原操作回执、尝试租约和策略指纹用于断线、重启、迟到回执和重复请求核销。
- **协议边界**：HTTP/SSE 面向 Studio 和脚本，ACP 面向 T3，MCP 面向 Orca，Multica 使用独立 Profile。所有入口最终调用同一 Runtime Engine。

当前版本只支持 `swarm/3`，不迁移旧状态，不覆盖旧实例。完整协议定义见 [`docs/turns.md`](docs/turns.md)，发布和限制见 [`docs/release-3.md`](docs/release-3.md)。

## 先在隔离环境试用

本机需 Git、Go 1.26+、Python 3.11+。`make build` 生成 `bin/swarmctl` 及同目录别名；下文命令假定其在 PATH。`make acceptance` 使用临时仓库和合成上游。试用独立的 macOS Studio 客户端：

```sh
python3 -B integrations/studio_demo.py --bin bin/swarmctl
```

首行 JSON 的 `home` 为临时实例目录。在另一终端运行 `SWARM_HOME=该目录 "/path/to/Swarm Studio.app/Contents/MacOS/SwarmStudio"`。连接后提交“区间规范化与序列化”。两条固定动作真实写文件并运行检查，不调用模型。脚本结束会移除该临时实例和合成交付，不要在这里放真实文件。

## 新建受控实例

只在空目录初始化，跨版数据不转换、不覆盖。为实例单独设置 `SWARM_HOME`，多实例还须单独设置 `SWARM_ADDR=127.0.0.1:端口`。在所有相关进程使用相同的值。先执行 `swarmctl init --project /absolute/path/to/demo --name sample`。检查 `swarmctl project resolve sample`、`swarmctl route-check`。可按项目名从 `~/.swarm/projects` 一级目录或软链发现项目，但授权绑定真实根、来源与提交。为示例项目配置下方可信检查后，任选入口：

- CLI：运行 `swarmctl serve`，在同一实例环境的另一终端执行 `swarmctl run --project sample --mode local --key task-001 --autonomy L3 --scope double.py,square.py --protected verify.py '按 verify.py 实现 double 和 square'`。仅分析可用 `--autonomy L0`。也可 `swarmctl submit examples/request.json --key task-002`。
- Studio：启动服务前执行 `swarmctl studio grant sample --control`，客户端只读 `studio.json`。省略 `--control` 即只读。首次授权明确追加 `--questions` 才开放受限侧问，合成实例禁用。默认只在本机执行；明确授权混合 Worker 时使用 `swarmctl studio grant sample --control --mode hybrid`，见[节点与授权](docs/operations.md)。仅需当前 `swarm/3` 服务，不依赖其他工作台。
- Orca：启动服务前执行 `swarmctl orca grant sample --control`，为专用 Bot 配置 `swarmctl orca-mcp --bot UUID --project sample --allow-runs`。每次调用重新核验宿主聊天，不接收手填聊天 ID。`goal_start` 需目标和稳定键，`goal_status` 只查询。
- T3：通过 `swarm acp --project sample --allow-runs` 和原生许可发起 `/new 目标`，`/status` 查看交付。
- Multica：`swarmctl multica grant sample --control` 后，使用独立 Profile 与 `multica.json`；绑定具体工作区、项目、Issue、受信目标、写范围和预算。参考 [隔离样例](integrations/multica/goal_probe.py)。

每个客户端可在同一实例按项目分别授权。用 `swarmctl project discover` 查看配置目录中的一级目录和软链；发现不授予权限。对应客户端重复执行 `grant` 可追加其他项目，同一项目不覆盖。启动或重启服务后生效。凭据和状态均在本机私有目录；不要把 `api.token` 交给渲染层。`serve` 独立于窗口，需要保持在线。`deploy/` 提供服务模板，关机续跑另验。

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

`project_checks` 自动追加。代码交付至少有一个已注册检查，支持 `policy.criteria` 和 `criterion_checks`。多项总控审查需逐项引用已绑定的检查。只读报告单独交付。仅对可信合成项目运行命令，文件范围校验不是操作系统沙箱。

`inspect ID`、`events ID`、`wait ID 900`、`artifacts ID` 和 `evidence ID` 分别读取快照、事件、停点、交付和推理证据。`decide ID 决策ID approve|reject` 处理必要决策；`accept ID 交付哈希` 另记人工验收。`pause`、`resume`、`cancel` 和 `message` 均针对指定 Run。结果未知先以原键核实，不重复提交；`recover ID ATTEMPT` 取远端原回执。仅在人工确认没有副作用时使用 `reconcile ID ATTEMPT confirmed-inactive`。`max_run_seconds` 包含暂停时间，`max_inference_requests` 保守预留每次生成和分类；达到 Runtime 或 Codex 上游请求额度就停止。当前契约不接受金额预算字段。

## 验证和发布

[Magpie 双组与模拟上游](docs/model-chain.md) · [工作区隔离](docs/layerfs.md) · [候选包](docs/release.md) · [Studio 路线](docs/studio-roadmap.md)。`make release-check RELEASE_DIR=/new/output` 只接收当前提交和未使用目录。只有单独验收真实模型时才运行 `python3 -B integrations/live.py --execute --output /new/dir`，该命令消耗已配置的模型资源。策略优化留给稳定后的 [SW-017](docs/evolution.md)。
