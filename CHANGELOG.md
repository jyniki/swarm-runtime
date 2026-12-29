# Changelog

本文件记录当前 native Runtime 面向开源使用者的行为变化。旧实验和历史验收材料不属于当前产品入口，统一保存在 `docs/archive`。

## Unreleased

- **总控进程退出**：Runtime 启动临时 Codex 总控时关闭该进程的分析上报，避免模型已返回后仍等待上报而触发执行超时。个人 Codex 配置、任务时限和重试策略不变。

- **总控评审超时**：区分单次超时与运行总时限。核对上游记录后，管理员可用 [`retry-review`](docs/goal-contract.md#总控评审超时后的恢复) 对相同补丁显式重试评审。Studio 需支持新修复记录，旧能力握手不再接受。

- **Studio 契约**：健康响应声明 `node_probe` 和 `repair_evidence_v2`。混合与远端项目明确节点的模型接入方式，可按需检查连接、Git 通道和 Jcode。修复日志必须包含结构化缺陷和决策依据，旧记录不可用于恢复。

- **ModelKit · 破坏性变更**：工作台协议 `swarm/6`、适配契约 `swarm-adapter/2`、SQLite `user_version=6`、策略 `native/5`、判档器 `swarm/task-v2`。最高任务目标为 `max`。总控和 Worker 按同一模型前缀规则映射，移除按角色转换档位的路径。模型调用新增必填 `mapped_effort`、`reported_effort`、`reasoning_tokens`、`evidence_source`；用量不再与生效档位混淆。旧版客户端和节点不得接管实例。

- **自主返工不因无进展封顶**：移除重复缺口和连续无进展触发的默认自动停止。目标未达标时持续修复与重规划；用户显式上限、授权边界、额度耗尽、未知结果核销和取消仍按各自契约处理。

- **Go 验收与返工**：Studio 的 `go-test` 命令改为 `go test -json ./...`，新项目须重新核对准确参数。检查失败时复核基线和候选补丁，先反馈失败用例；失败集合只供诊断，仍需整条命令通过才能交付。

- **追问**：取消每个目标最多三问的限制。仍只允许一个在途问题，未核销结果或当前执行因服务商额度耗尽阻塞时拒绝新追问。

- **按检查进展返工**：移除默认 2 小时、48 次执行、2 次返工的总量限制。明确的正整数上限继续生效。修复记录 `passed_checks` 用于审计实际检查进展。

- **远端执行契约变化**：远端模型任务要求双方支持 `worker/2` 和双向 `node-worker` 通道。`nodes.<节点名>.model_access` 默认 `coordinator`，由总控调用供应商并核对回执摘要；`direct` 需显式配置。Studio 混合与远端授权绑定接入方式，不降级到旧节点。模型请求默认无累计上限，显式正整数上限继续生效。

- **并行额度耗尽**：协调器获知明确的额度耗尽错误后，同一 Run 的本机与远端 Worker 不再获准新的模型请求。被拒绝的续调不消耗返工次数，后到的普通失败不会覆盖额度原因。已获准的请求仍可能完成。401、403 按网关拒绝处理。

- **生成检查契约变化**：`test-model`、`test-controller` 和 `test-worker` 在 `--confirm` 前必须提供新的小写 UUIDv4。回执新增 `client_request_id`，只用于核对服务记录。当前 Runtime 为 `4.0.0-alpha.7`，不接管以前的实例。

- **候选比较**：同组候选任务的 `depends` 列表（含顺序）和 `acceptance` 必须一致。此前可提交的混合输入计划现在会在 Worker 执行前被拒绝。详见[目标契约](docs/goal-contract.md)。
- **并行证据**：正常网关对照要求 `worker_overlap_ns` 为正整数，按 UTC 纳秒核对两个 Worker 的执行窗口，并核对各自写入的文件。旧对照记录不能用作当前验收。
- **生成等待时间**：创建前与托管实例的单次生成检查上限调整为 12 秒，目录仍为 7 秒。超时不自动重发。
- **单端验证**：`studio test-model` 在创建实例前按指定通道、地址和模型发送一次固定请求，必须显式确认。不会创建 Run，也不要求另一端配置。
- **仅同版恢复**：安装记录绑定当前 Runtime 发行版本。旧版或无发行版本的记录只返回诊断；请在新的空目录创建实例。

- **模型检查回执变化**：目录与单次生成检查遇到 HTTP 429 时返回 `quota_exhausted`、`rate_limited` 或 `limit_unspecified`。移除 `limited`，客户端需同步更新。仅使用结构化错误码，不返回错误正文或自动重试。
- **单次生成检查**：本机受控实例可分别确认 `studio test-controller` 与 `studio test-worker`，每次只向一个接口发送固定短句，可能消耗额度。检查不创建 Run，不自动重试；目录可见和生成通过分开报告。
- **证据格式变化**：每条请求保留 `effort_reason`。新实例只接受 `swarm/6:native/5:4.0.0-alpha.7` 安装头。只支持全新安装和同版恢复，不转换旧状态。
- **本机接入**：`swarmctl agent-status` 单独报告 Codex 登录状态和 Jcode 的 DeepSeek 配置，不验证推理能力。`swarmctl studio providers INSTANCE BINDING` 在补填密钥前核对原项目和实例，只返回绑定信息与服务地址。
- **本机服务目录检查**：用户主动运行 `swarmctl studio catalog INSTANCE BINDING BOOT_ID` 后，已核对授权的运行中 Studio 服务才访问已配对服务的模型目录。请求不带目标、对话、文件或项目路径，不派发任务、不跟随重定向；回执按角色列目录状态，不包含服务地址、认证值或上游原始错误正文。
- **安装与发行**：Python 低于 3.11 时，在安装和发行检查写入目录前给出提示。
- **原生模型路由**：Runtime 只接受 `provider_profile=native`、`provider_version=native/5` 和 Controller、Worker 两个显式服务地址及对应模型名（可共用同一网关）。旧 Provider、旧网关字段和旧配置直接拒绝，不做迁移或回退。
- **Agent 绑定**：Codex 负责规划与评审，Jcode 负责并行执行；分类器只决定当前任务的推理强度。请求模型、本地判档建议、实际模型、有效档位和费用分别记录，未知值不推断。
- **Fail-closed 路由**：判档无效或端点检查失败时，不发送生成请求，也不跨模型重试。
- **原生诊断**：`swarmctl route-check` 只检查端点和密钥配置，不发送模型请求；`swarmctl doctor` 额外检查本机工具、项目基线和公开路由证据。
- **Provider 配置**：Studio 和 CLI 只接受项目外的四字段 JSON 文件或两个显式端点与对应模型名。文件拒绝软链、重复键、额外字段、非 HTTPS（回环除外）、用户信息、查询和片段；密钥只从 Runtime 进程环境读取。
- **公共协议**：公开输出固定为 `swarm/6`，诊断中的 `route_checks` 顺序为 `controller`、`worker`。协议或 Provider 版本不匹配时只返回诊断，不读写业务项目、不派工。
- **平台包安装**：macOS arm64 和 Linux amd64 归档附带安装器、校验清单和双语安装指南。安装、卸载及同版恢复都拒绝覆盖其他版本或软链目标。
- **工作台边界**：Orca、T3、Multica 和 Swarm Studio 是平级入口，共享 Runtime 的状态、证据和交付判定，不各自维护调度器或路由配置。

## 迁移边界

当前版本只支持全新安装和同版本恢复。旧 Provider 或旧网关配置不会被读取、转换或兼容；历史材料仅供审计，不得作为当前验收证据。
