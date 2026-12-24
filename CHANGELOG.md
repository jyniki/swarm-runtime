# Changelog

本文件记录面向开源使用者的行为变化。内部验收日志和历史样本见 `docs/archive` 或当前发布记录。

## Unreleased

- **已配置网关检查**：`swarmctl gateway-check --configured` 在检查期间暂停该实例的新模型请求，失败或取消后持续拦截，完整复检通过后解除。无参数诊断不改变实例。

- **派工前诊断**：安装后可直接运行 `swarmctl gateway-check`。命令内置平台归档的 `gateway_check.py`，使用 Python 3.11+ 和 Magpie 执行双组 24 例隔离回放。无需项目或模型账号。缺少工具或检查失败时输出 JSON 并以非零状态退出。结果只供诊断，不授权真实派工。

- **平台包安装**：macOS arm64 和 Linux amd64 归档附带 `install.py`、`package.json` 和双语 `INSTALL.md`。安装、卸载及同版重装只需 Python 3.11+，与源码安装共用文件核验和防覆盖逻辑。

- 总控账户明确拒绝 Responses 工具调用时返回 `responses_required`，与一般网关拒绝、额度耗尽和限流分开。

- **CLI 等待结果**：`swarmctl wait` 保留与 `inspect` 相同的事件游标和当前阻塞诊断。阻塞和取消仍返回非零退出码，客户端可直接读取标准输出中的快照。

- **源码卸载**：`make install` 新增同目录 `.swarm-install.json`，名称已占用时拒绝安装。`make uninstall BIN=原目录` 仅移除本次安装且仍匹配的四个入口和记录，保留其他文件与实例数据。无记录的安装不自动接管。

- **工作台阻塞诊断**：`inspect`、授权快照、Orca 和 T3 返回本次阻塞尝试的 `model_failure`。Multica 通过原生错误事件报告原因，不写成功评论。合成模型链在阻塞时输出 `BLOCKED` 并以非零码退出。见[错误码和复验](docs/model-chain.md#工作台阻塞诊断)。

- **Magpie 独立回放**：`benchmark.py --replay-only` 分别检查总控 Responses 和 Worker Chat Completions。缺少分类回执、判档无变化或分类失败后仍生成均返回非零。`--skip-replay` 只用于独立容量测试，不能与 `--replay-only` 同用。见[诊断说明](docs/model-chain.md#单独检查-magpie)。

- **分类状态证据收紧**：HTTP 200 缺少 `X-Magpie-Classifier-Status` 时阻断本回合，原因 `classification_unverified`。拒绝响应保留额度、限流等原因。正常对照阻塞时保留脱敏的 `control.json`。

- **固定模型预检变更**：模型组以外还须逐个核对 `openai`、`deepseek`、`jevgo` 均未配置备用模型。`doctor` 和 `route-check` 增加三个 `fallback/` 阶段，策略指纹随之改变。旧诊断和策略指纹不能用于新任务。

- **总控决策范围**：隔离 Codex 规划和评审关闭内置网页搜索，避免工具适配时丢失模型错误码。个人 Codex 配置不变。

- **总控重试策略变更**：`route-check` 与 `doctor` 新增 `controller_errors`，无法核对 `openai` 的 `errors=pass` 时阻止派工。仅有 429、通用 `rate_limit_error` 或相互矛盾的额度与限流信号时，回执使用 `limit_unspecified`。通过[隔离对照](docs/model-chain.md#总控额度与限流对照)分别核对停止派工和原因识别。

- **项目登记**：`init --project` 和 `project add` 要求 Git 根目录已有提交，实例位于项目外。项目校验失败不再创建实例锁或改写项目列表。空路径和单独的 `init --name` 会被拒绝；无项目时仍可直接 `swarmctl init`。

- **发布预演**：手动运行 `Swarm Runtime release` 仅验证选中提交的 Linux 与 macOS 包，不再接受 `tag` 输入或发布。正式发布仅由版本 tag 推送触发，见[双平台流程](docs/release.md#github-双平台预演和发布)。

- **稳定性验收**：`stability_gate.py` 要求完整的同提交构建目录，把验收报告写到目录外。仅保留两个程序和 `local-check.json` 的目录不再有效。见[本机网关检查](docs/stability-gate.md#本机网关检查)。

- **模型预检与回执**：拒绝有额外路由值的模型组、缺少有效模型条目或声明数量不符的分类器清单。任务与侧问拒绝显式超时、回退或相互矛盾的分类状态。未提供分类状态的网关仍须通过[独立故障检查](docs/model-chain.md#正式模型验收前的故障检查)，仅凭 HTTP 200 不能证明判档成功。
- **离线验收**：按[提交和平台](docs/release-4-evidence.md)记录测试范围，分别核对双机固定动作、工作台联调和托管 CI；这些结果不替代真实模型或正式发布验收。

- **Multica 单端试用**：新增 `make demo-multica MULTICA_SOURCE=/path/to/clean/multica-v0.16.1`。`lab.py` 默认只验证 Multica 指派、重投及评论去重；原跨端轮换与固定动作取消专项改为显式 `--interop`。见[验收范围](docs/multica.md)。

- **ACP 和 T3 试用入口**：`make demo-acp` 改为不依赖桌面宿主的 ACP 会话恢复检查；`make demo-t3` 独立运行临时 T3 服务。两种模式都可从[原生 Demo 包](docs/release.md#试用-acp-或-t3)启动。发布复验会用解压后的 `swarm` 重新加载会话并核对执行尝试。跨端绑定保留为独立专项。
- **远端验收入口变更**：真实模型混合、断线和审批前重启统一从 `stability_gate.py --execute` 启动。`dual_node.py` 和 `managed_live.py` 独立运行只做无推理检查。原直接执行参数已移除。单次诊断与完整批次分别留证，见[单次远端验收](docs/stability-gate.md#单次远端验收)。

- **单端真实模型验收变更**：CLI、Studio、Orca、T3、Multica 和返工专项每次都先执行隔离网关正常对照、七项故障检查及两项 429 停工与归因检查。失败时保留 `gateway/`，不会启动面向真实模型的 Demo 服务。通过后仍须核对程序、工具版本和本次报告。见[复验步骤](docs/model-chain.md#显式使用真实上游的隔离测试)。

- **路由预检收紧**：两个目标组及其模型的推理档位不可重复、为空字符串或带首尾空白。发现 `invalid_levels` 即拒绝派工。公开诊断 Schema 同步校验探测顺序、工具清单、模型绑定和判定结果。见[预检诊断](docs/model-chain.md#预检诊断与冷启动复验)。

- **源码安装变更**：`make install` 需要 Python 3.11+，在目标文件系统暂存构建并独占创建四个命令，不再刷新仓库的 `bin/`。拒绝软链目标目录和已占用的入口（含失效软链）。遇到并发冲突时撤回本次仍可确认归属的文件，保留其他程序和原安装。
- **首次试用**：新增[英文入口](README.en.md)。`quickstart.py --verify 结果目录` 可离线重复复验合成样例；修复结果位于其他 Git 仓库内时手动应用补丁显示成功却遗漏文件的问题。
- **分发包变更**：两个平台的 Runtime 包增加 Apache-2.0 许可和分平台生成的第三方声明，Demo 包增加许可。原生复验拒绝缺件或声明不匹配的旧包，发布文件总数不变。
- **稳定性验收变更**：混合与断线批次连接远端前须通过本机合成正常对照、七项故障和两项 429 检查。缺失、重复、跨批复用或修改 `limits.jsonl` 均不放行。新增 `--series gateway` 单独复验，不使用 SSH 或真实模型。缺少 Worker 写入次数、节点或连续请求回执均不能计入通过样本。见[复验要求](docs/stability-gate.md)。

- **真实模型验收变更**：独立 Jcode 只开放 `write` 时，使用完整工具事件核对每名 Worker 的写入次数。区间 Demo 不接受没有写入证据的历史样本。新增 `test_model_chain.py --gateway-faults`，分类器失效后仍生成的网关不能通过正式模型验收。见[模型链检查](docs/model-chain.md)。

- **总控决策契约变更**：规划、评审、交接与候选选择要求明确的 `accepted`、`reason`、`tasks`、`selections` 和任务级 `write`、`depends`。不接受缺失、重复、大小写别名、`null` 或非法 UTF-8，不会用最后一个值覆盖审批或写入范围。见[适配契约](docs/adapter-contract.md#总控决策)。

- **发布复验要求变更**：本地与跨平台构建使用一致的 Go 参数。复验须安装 Make、使用相同补丁版本的 Go 并提前准备模块缓存；两个平台均从源码重建并匹配后才会执行原始下载包。

- **Orca 管理接口变更**：`GET /v1/orca/{ref}` 以 `bound` 和 `id` 明确表示绑定状态。未绑定返回 HTTP 200、`bound=false` 和空 ID，存储故障返回 HTTP 503。缺失、重复、类型不符或相互矛盾的字段会被拒绝，旧响应不再被当作有效绑定，请使用同一构建的服务和 MCP。新增 `orca-mcp --check-runtime` 只读诊断，不启动任务。
- **破坏性变更**：工作台快照移除网关请求与响应标识。当前阻塞可定位到 `blocking_attempt`，逐次请求暴露 HTTP 状态和脱敏失败分类。模型响应必须提供有效终态和内容；失败或结果未确认时拒绝同一回合再次生成，不自动重发。现场、双机与离线验收同时检查 HTTP 和失败字段。

- 自动返工前检查剩余次数能否覆盖最短交付路径，不足时保留原失败和修订。Multica 实连 Demo 的本地授权使用与 CLI 相同的完整验收描述，Issue 标题只承载短目标。
- 总控规划和返工均收到 `max_tasks` 硬上限，包含只读任务。空计划与超限计划分别诊断，均不截断、不派工。
- **破坏性变更**：T3 ACP 不加载未绑定 `swarm/4`、实例与项目范围的会话。恢复时只查原回执，不重发命令。Demo 缺少会话绑定时不再从孤立回执自动补绑。

- `swarmctl evidence` 只导出 `schema="swarm/4"`，绑定 Run、Goal、修订、基线和核验后的交付哈希。旧数字 schema 不再作为验收证据。
- 双机稳定性门禁移除 `--stop-usd`，上游额度不足或运行限额触顶即停止。`workbench.py` 只查询原生 Demo 会话。
- 每个平台的发布产物附带与二进制摘要绑定的 CycloneDX 模块清单；标签、提交或版本不符时拒绝发布。
- 引擎改用统一的存储事务、回执状态处理与执行器分派。拒绝只有空白理由的总控决策，未知任务种类不再进入总控，Worker 清理失败不标记成功。
- 拆分引擎、SQLite、调度、授权、路由、Worker 诊断、租约和交付审查，公开 `pkg/protocol` 与 `pkg/client`。参见[代码地图](docs/runtime-packages.md)。
- 管理客户端仅接受严格的 `127.0.0.1:端口`，写入响应丢失时按原键核销。**破坏性变更**：仅接受 `swarm/4`、SQLite user_version 4 和同版证据。配置和握手要求显式 Codex / Jcode / Magpie 绑定。仅支持全新安装或同版恢复，不自动迁移。
- 补充公开仓库治理文件、白底架构图和执行流程图。
- 统一当前 `swarm/4` 发布状态说明。
- 将 Go module 迁移到 `github.com/jyniki/swarm-runtime`。**安装路径变更**：根包不再可安装，使用 `go install ./cmd/swarmctl`，命令名改为 `swarmctl`。

## 版本规则

- `0.x` 版本允许公开 API、配置和 CLI 发生破坏性变化，但必须在这里记录。
- `1.0.0` 之后，破坏性变化需要迁移说明或明确声明不支持迁移。
- Runtime 协议版本与产品版本独立。协议不匹配时拒绝连接，不自动迁移旧状态。
