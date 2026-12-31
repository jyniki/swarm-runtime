# Swarm Runtime 4.0.0-alpha.8 · 开发候选

当前 Runtime 使用 `swarm/6`、`native/8` 和 `swarm/task-v3`。Runtime 可独立使用；Studio 是单独构建的客户端。当前是 ModelKit 开发候选，尚未发布正式安装包。[前版验收记录](release-evidence.md)只适用于当时的提交和程序摘要，不能代替新版实测。

## 当前安装入口与活动服务复核 · 2026-12-31

本机和 `rt_dev` 的四个默认 CLI 入口已指向 Runtime `36cf9a2def88573e94de6257b54a799ca8f889d6`。macOS arm64 与 Linux amd64 程序摘要分别为 `c266c3e9ee45b8e1fdd1101988e23a5265b2a05f8146de81bfb603f89973e994` 和 `3dc41d2d4af6f1756eaa5a67a86016b43118a98747a24c17e7a2de30af82f713`，均与 Runtime 原生发布预演的成品一致；两端的版本安装回执已核验。两个系统的既有 CLI 也分别通过隔离 Demo 冒烟：CLI、MCP、HTTP/SSE 游标、三个来源绑定、服务重启、幂等去重和干净 Git 集成都通过；未访问真实项目或模型。仓外的 macOS 与 Linux 冒烟 evidence SHA-256 分别为 `4f9c2cfef8facd392458432643947be19b7c604fac04753f8aceefc362d6a594` 和 `997627ea3d53f2fa0bbf097c498ae8ce493c69503a4fcb88901b6496df0e0a49`。

默认 CLI 切换后，2026-12-31 又完成了三处服务的受控切换。`rt_dev` 的 `swarm-runtime.service` 从 PID 2773218 重启为 PID 3207325；本机 `local.swarm.runtime` 与 `local.swarm.orca-native-demo` 分别从 PID 21796/21517 重启为 PID 82438/82441。新进程均从 `36cf9a2` 路径启动。切换前后远端与本机两份 Run 列表摘要逐字节一致，实例 ID 保持不变；健康检查均报告 Runtime `4.0.0-alpha.8`、0 个 Worker，远端 systemd 服务 active。本机旧 `fea7b5f` 目录已移入废纸篓，远端旧目录已从安装树清除。Runtime main 合入与文档更新后的 Linux/macOS 离线检查及安全检查均通过：https://github.com/jyniki/swarm-runtime/actions/runs/52935841748 和 https://github.com/jyniki/swarm-runtime/actions/runs/52935841868。`fea7b5f` 到 `36cf9a2` 之间只有文档提交，没有 Go 源码变化。

Studio Build 117 配对包已有独立合成交付与恢复验收；已安装的旧版 Studio 仍在运行，因此尚未替换 App，也未把后台/合成证据记作 GUI 或真实模型验收。

## 当前候选的真实 ModelKit 校准 · 2026-12-30

在 `rt_dev` 的 Runtime `36acb3c` / `4.0.0-alpha.8` 上执行一次显式 `--confirm` 校准。Worker `deepseek/deepseek-flash` 的 Chat Completions 原生参数为 `reasoning_effort`：`low → low`、`medium/high → high`、`max → max` 三组短文本均返回 `generated`。Controller `openai/gpt-6.3-astra` 的 Responses 原生参数为 `reasoning.effort`；独立 `low` 校准探测超时，其他档位在该校准中保持 `untested`，没有重发或推断。

同一 Runtime 的真实远端 `hybrid-once` 交付回执另含两条成功的 Controller Responses：一条发送并报告 `medium`（84 reasoning tokens），一条发送并报告 `high`（107 reasoning tokens）。一条 Worker 回执有 409 个 reasoning tokens，另三条用量为 0；Worker 未声明精确档位。这里的 `reported` 来自供应商响应正文，`observed` 只表示正用量。它们分别证明服务报告和用量观察，不证明模型内部实际采用何档，因此不产生 `effective_effort` 结论。

校准只证明 Worker 的映射参数可完成短文本请求，不能证明模型内部实际生效档位；Controller 低档独立校准结果仍为超时，但常规交付已有 `medium` 和 `high` 的响应档位报告。Runtime 继续分别记录 `mapped_effort`、`sent_effort`、`reported_effort`、`reasoning_tokens` 和 `verification`，不把请求档位升级为 `effective_effort`。校准记录位于 `~/.local/share/swarm-dev/evidence/runtime/modelkit-calibration-36acb3c-20261230-1817/calibration.json`，SHA-256 为 `daf0f4f4758a3d8ab5b7e2ef3c0f6e665c1d9088828827e6546a88b5a4d3d49f`；远端交付回执位于 `~/.local/share/swarm-dev/artifacts/runtime/hybrid-once-36acb3c-20261231-015507/01.json`。

## 当前默认远端服务的 Codex/Jcode 实跑 · 2026-12-31

在 `rt_dev` 当时常驻的 Runtime `36acb3c` / `4.0.0-alpha.8` 上，用独立 `remote-demo` Git 项目提交一次 L3 目标。systemd 服务环境中的 Codex 0.180.0 与 Jcode 1.12.0 均可发现；Controller 经 Responses 调用 `openai/gpt-6.3-astra` 两次，Jcode Worker 经 Chat Completions 调用 `deepseek/deepseek-flash` 十次。两个独立 Worker 实际并行，随后一次集成和一次评审均通过；共 12 次请求、5 次成功尝试，`go test ./...` 与 `go vet ./...` 均通过。Run 为 `ready`、目标已验证但尚未人工接受，交付 SHA-256 为 `acd4cc02af1609204fd39f282aacec10c0578c538ea284f6d292f3386809ef4c`。原 Demo 检出干净，交付留在独立 Worktree。

该实跑证明当前默认服务能启动两种 CLI 执行器并通过 ModelKit 完成实际推理；它与 SSH 非登录 Shell 中省略 `~/.local/bin` 的 CLI 探测结果分开。`agent-status` 检查的是 Codex 个人登录和 Jcode 自身的 DeepSeek 配置，不等价于 Swarm Provider 可用性。Worker 的十条响应有八条带非零推理用量、两条用量为零，但均未声明精确档位，`effective_effort` 仍为 `unknown`；不得从发送参数或 Token 用量推断。

仓外记录目录为 `~/.local/share/swarm-dev/evidence/runtime/active-default-36acb3c-41739627814cef8d79c50d42/`。`evidence.json` SHA-256 为 `121e24649da39ffaf17a67ecfd56ceea8d71e79263bda9bb0fa0e6208c2e8742`；`summary.json` SHA-256 为 `b91bc5d647a1a462cad1439f6336bd13ef109b3c084e50899d240c5e985dd29b`。这是一轮自建 Demo 实跑，不代表长时稳定性、故障接管或用户业务项目验收。

同日完成验收后，将 `rt_dev` 的 `~/.local/opt/swarm/current` 从 `36acb3c` 切到 `f1e685a`。两个目录中的 Linux `swarmctl` SHA-256 相同，均为 `8828491df250b9f75304c0af4c98ecf2d3384fdb280a82d6d19ce6aff5eeb197`；这次切换更新安装来源指针，没有改变二进制内容。Runtime 服务重启后仍健康，实例 ID 未变，两个模型通道的 `route-check` 通过；四个 `~/.local/bin` 入口都解析到 `f1e685a`。已有 Run `41739627814cef8d79c50d42` 在重启后仍为 `ready`、请求数 12、交付哈希不变，新增请求为零。后续清理时核对 `36acb3c` 与 `f1e685a` 的四个入口摘要完全相同，且服务进程和默认入口均指向 `f1e685a`；旧安装目录已移入远端用户废纸篓保留恢复副本，不再占用活动安装目录。此前 120 秒离线实跑的 `f1e685a` 证据与这次当前服务在线实跑分开计数；此项没有再次提交模型请求。

2026-12-31 另一个远端 Demo 的真实 Run `70ab555998f28269694e5e06` 由总控规划为单 Worker，集成通过 Go 测试和 vet。总控评审收到 HTTP 408，Run 进入 `blocked`。在独立克隆复放原补丁并复验通过。该样本只计入故障恢复专项。

同版候选 `a0ecc141692e94b59a8fd8212d045b69084f538d` 在服务器从 Git 构建，Linux 二进制 SHA-256 为 `09288c5ef46b908baa2063d3ebd241dc337e8b1040772f3024f9e6f6be44072f`。确认 Demo 服务空闲后临时切换执行程序，显式执行一次 `retry-review`。原 Run 恢复为 `ready`，新评审 HTTP 200，目标已验证但未人工接受。模型请求数从 9 增至 10。原规划、Worker、集成与补丁摘要 `94d214b998a5c13e14396567bb11944c588a265a495e840d63ae08645b89bd33` 保持不变。同键重放并恢复原服务后仍为 5 次尝试、10 次请求。此时恢复的是 `f1e685a`。

PR #39 合入后，Mac 与远端默认入口均切换到 `fea7b5f8a2a70916a2da2d20cd41a8426be80f4a`，版本仍为 `4.0.0-alpha.8`。Linux 的二进制 SHA-256 与上述实测候选相同。新 SSH 会话的四个入口和 systemd 进程均使用新构建，两个通道配置预检通过，5 个既有 Run 的状态、尝试数、请求数和交付摘要均未变化。后续治理已将旧安装从活动安装树撤出；截至 2026-12-31 复核，远端 `~/.local/opt/swarm` 仅保留 `fea7b5f`，默认入口和服务均指向该版本。Mac 二进制 SHA-256 为 `d926b8ed2bfb69d4c50755ce77dfecc707209c3650dcf0664d4bb2eb3f8c2746`。本机 Orca 隔离实例使用同一正式 CLI，当前仍运行在独立 Demo 状态目录。

### 有界远端断线连续性 · 2026-12-31

使用 rt_dev 当前 `4.0.0-alpha.8` / `swarm/6` 安装，运行隔离的临时 Linux 协调器与自建 Git Demo。提交连接退出后，固定动作在无客户端约 8 秒期间完成两个 Worker 与一次集成；新 SSH 会话读回同一 Run、三个尝试和相同交付摘要。原始仓库保持干净，重复提交没有重复派工，模型请求为 0，临时服务与目录清理通过。Run 为 `awaiting_review`，没有自动验收。记录位于 `~/.local/share/swarm-dev/evidence/runtime/remote-continuity-b93a633-20261231-recheck/evidence.json`，SHA-256 为 `76287f5158d7baaa34adb6f0047a3a3a761c5b7c3a81b3bc63d94efe5a590ad7`。此项证明有界断线期间的固定动作恢复，不证明真实模型长任务或常驻服务故障接管。

随后以同一 Linux Runtime 摘要复验 `--managed` 路径：只创建随机命名的临时 systemd 用户单元，注入一次主进程崩溃，观察自动重启一次，并完成两次带代次栅栏的协调器交接。旧协调器启动和运行中交接均被拒绝；决策、三个尝试、交付摘要与事件游标恢复一致，重复审批无副作用。1 Run、0 模型请求，最终已验证但未人工接受；临时单元和 Demo 目录清理通过。记录位于 `~/.local/share/swarm-dev/evidence/runtime/remote-managed-continuity-b93a633-20261231/evidence.json`，SHA-256 为 `b4b3bcffb07ba87eb1f852aeee0b4b2f7c0f214fb73a74baef3ded759b68667e`。此项验证瞬态 systemd 故障恢复，不等价于常驻生产服务或真实模型长任务。

2026-12-31 使用同一验收提交的 macOS Runtime（SHA-256 `4cce9e9bff218d2897ccfa59ac302eaf346bc583cce8a1819fc39099cc8be4fd`）和 T3 Code `v0.1.16` 运行隔离 ACP 宿主冒烟。真实 T3 进程完成 1 Run、1 Worker、1 次集成；同一会话重启后恢复原 Run，未重复派工，原 Demo 检出干净，模型请求为 0。该项仅验证当前 ACP 宿主协议与会话恢复，不等价于 SW-024 的 2 Worker 真实模型交付。脱敏记录位于 `~/.local/share/swarm-dev/evidence/runtime/t3-acp-host-smoke-f1e685a-20261231/evidence.json`，SHA-256 为 `f6554a384b4194ac7325c8c56334666543c722af1c35e92dc36281ce6aa550f8`。

2026-12-31 使用 Runtime `f1e685a06865c9263770926800ac7654a473c4c0`、macOS CLI SHA-256 `4cce9e9bff218d2897ccfa59ac302eaf346bc583cce8a1819fc39099cc8be4fd` 和 Multica `0.16.1`（源码提交 `c0409c2666eeb36b8f8cad3ff52a5b09aa55f31b`）运行隔离原生 CLI 宿主冒烟。完成 1 Run、1 Worker、1 次集成和 3 个宿主任务；重复查询复用 1 条回执，合成提及没有派工。Run 保持 `awaiting_review`，模型请求为 0；原始检出干净，临时环境清理通过。此项只证明 Multica 宿主任务与回执复用，不代表真实模型或 SW-024 双 Worker 交付。证据位于 `~/.local/share/swarm-dev/evidence/runtime/multica-host-smoke-f1e685a-20261231/evidence.json`，SHA-256 为 `4a78adfed9c3fb6cb7f1a96f59aa49dcd3032a1cdfb930847f00dd27bde914ba`。


## T3 与 Multica · SW-024 真实模型双 Worker 交付 · 2026-12-31

基于 Runtime `afd1259aac856704e740ba8bb6cb7678a0550e8a` 构建的 macOS CLI（SHA-256 `4cce9e9bff218d2897ccfa59ac302eaf346bc583cce8a1819fc39099cc8be4fd`），分别通过 T3 Code `v0.1.16` 与 Multica `0.16.1` 的隔离自建 Demo 完成独立 SW-024 实跑。每端均为 1 Run、2 个并行 Worker、1 次集成、5 个成功执行尝试、6 次模型请求；交付补丁复验通过，原始检出保持干净。Codex 使用 `openai/gpt-6.3-astra` Responses 两次，Jcode 使用 `deepseek/deepseek-flash` Chat Completions 四次。两端使用同一已预检策略指纹，未使用合成宿主身份。

|入口|Run|交付 SHA-256|`evidence.json` SHA-256|
|---|---|---|---|
|T3|`acdc4a62b498525868aa75f8`|`76a8a372da212969e6d97433f9600e1251482a736d5bf6db844a9925faacf557`|`bb679fb639a7739692c57be2a0128497fda2401436bcca0a509d1869c5fecbb2`|
|Multica|`a62c0ba0767714cebbbf95b8`|`c03fb8c098226c9d7c3d4cb47d85e94e058986bc9e928cf78a9a72896b0504f8`|`9bc8d554c7e28454b6fecf9c686dc576cd1068768527d4550ea28d15aa90cc83`|

两份真实模型回执仍为 `model_origin=unverified`；它们证明各入口通过已配置 Provider 完成模型交付，不独立证明供应商内部模型身份或实际生效推理档位。该项不替代 Orca 正式 Bot、Studio 真实窗口或正式签名分发验收。

## Orca 原生 Bot · SW-024 与 LayerFS · 2026-12-31

本机 Bot 移除旧 `swarm-demo` 登记并启用 `swarm-native`，使用 `swarmctl orca-mcp` 连接独立 Demo 实例。旧桥接退出后将旧安装目录可恢复地移入废纸篓，原 Home Chat 保留。默认本机 `SWARM_HOME` 仍因旧字段 `isolated_routing` 报 `contract_mismatch`，未修改或迁移。

使用真实 Orca Bot 新聊天提交 `0811db8636aa8b399be776b0`。Runtime `4.0.0-alpha.8` 在自建 Go 项目基线 `a40c17c` 完成 1 Run、2 个并行 Jcode Worker 和 1 次 Git 集成。两个 LayerFS 检查点不同，Worker 执行重叠 9.63 秒。Codex 两次、Jcode 十二次模型请求均返回 HTTP 200。原聊天只读查询返回相同 Run 和交付摘要，尝试仍为 5 次，请求仍为 14 次。目标 `verified=true`、`accepted=false`。

交付补丁 SHA-256 为 `1c5c9383c05595e8654f97fca553876cf8fa5e7388bc709f1b6769d91b355c79`。在独立 Git 克隆复放后，`go test -count=1 ./...`、`go vet ./...`、差异检查及额外的整数边界和空结果编码测试通过。原始检出干净。仓外摘要 `evidence/runtime/orca-native-20261231/0811db8636aa8b399be776b0/evidence.json` 的 SHA-256 为 `af9d5421b5f83af9a8a4e7d30f950f522d5512602536e67379c05db7c4e9825c`。此项从 Orca CLI 触发真实 Bot 聊天，未操作图形窗口。

## ModelKit 变更

- [适配契约](adapter-contract.md) 升至 `swarm-adapter/5`。健康响应按 Agent 声明 Provider、Model 和协议；Task 只影响推理强度。预检诊断与调用证据独立返回。旧的绑定、配置和回执均拒绝。
- `internal/routing` 按任务结构给出 `low`、`medium`、`high` 或 `max`。`internal/modelkit` 按模型前缀转换为供应商参数；总控与 Worker 不再有各自的档位转换规则。总控走 Responses；Jcode 可选择 Responses、Chat Completions 或 DeepSeek Messages。
- [新版 Schema](swarm-6-schema.json)要求模型调用带 `mapped_effort`、`reported_effort`、`reasoning_tokens`、`effort_issue`、`verification`。详见[观测边界](model-chain.md#观测边界)。服务报告和推理用量分别记录，不推断内部档位。
- 更新 Runtime、客户端和节点后使用全新实例。旧实例保留原目录，只有原版程序能恢复。没有跨版本转换、双读或静默回退。

## 安装与验证边界

- Go 管理客户端与 Multica 项目入口在首次业务访问前分别核对健康响应。拒绝重复键、重复能力、缺失或无效的协调器身份和混用管理端与项目端的响应。健康检查通过后仍需核对项目授权与基线。

- 只在空目录初始化。状态库安装头为 `swarm/6:native/8:4.0.0-alpha.8:artifacts/4`，不接受其他版本或未绑定发行版本的安装头。协议、配置、状态或证据不匹配时停止业务访问和派工；不会迁移或覆写已有数据。
- [双模型配置](model-chain.md)仅包含两个端点与两个模型名。运行时按[任务结构](internal-routing.md)决定推理强度，不调用分类服务。`agent-status`、`route-check` 和 `doctor` 是诊断命令，不能证明上游可推理或账号有余额。
- 发布检查以同一干净提交的 `SHA256SUMS` 和原生平台复验记录为准。配对包另核对 `pair.json` 中的两端提交与程序摘要。旧版的 CI、包签名和配对记录均不作为本版证据。
- 当前候选对可恢复失败持续返工，重复缺口与检查数不变不会自动阻塞。显式执行上限、模型额度、权限和未知结果核销仍有效。旧实例仅用于原版本，不导入新目录。
- SQLite `user_version=6`。版本号与表结构、安装头分别核对；不手工修改版本号或重用旧状态库。

## 本机直连验收

> 以下全部为前版 `4.0.0-alpha.6` 样本，包括 Build 99、`f1a0cd0` 和 `0933ec8`。它们不证明当前 `swarm/6` 的直连、适配器或跨机执行已经通过验收。

2026-12-28，Runtime 候选 `f1a0cd0`，macOS arm64 程序 SHA-256 `3d5b669f9c6b8cff3b9efd3c141746af10d98fff8c06df87cbe4b42f96628b37`；Studio 源码 `4949d76`，Build 99。各入口独立提交自建 Git Demo，均得到 1 Run、2 个同时执行且成功的 Worker、1 次集成。原始检出干净，交付补丁已独立重放。每行仅代表一个样本，非容量或稳定性统计。

|入口|生成请求|报告的推理 Token|仓外 evidence.json 的 SHA-256|
|---|---:|---:|---|
|CLI|6|986|`d2b4d571a2239474cd5dd7fc10a3b0d9c28e697fd8b5407cc7fbdf22097d30fa`|
|T3 Code · ACP|6|1743|`7ea4f2fdeec364bfced07c18d21597a2b77e113a07c4afd89ad3fd7916bad422`|
|Orca · MCP（模拟聊天身份）|6|981|`f1844c659807251fdbada5acecb9ac6a0335900e2d61a1cc5589e99a6c627664`|
|Multica · 隔离工作区|6|1009|`6615b3288efa8c98fbcfccea4ededb8ac0a8f5e72020bc795a682ff1ac983c79`|
|Studio · Swift 客户端|7|714|`9d54f6d0dcdb5dec5f78043ea63dccdad0ca28f7f3667b1bc2fa823dc12407d5`|

- 直连 DeepSeek，Codex 总控使用 Responses，Jcode 使用 Chat Completions。31 次请求均发送 `high`。Studio 样本中有 6 次目标为 `medium`，按模型规则映射到 `high`。合计 10 次收到正文声明，21 次只有用量。实际生效档位全部为 `unknown`，`model_origin` 为 `unverified`。各端输入不同，不能按用量排名，也不能据此声称模型内部档位已确认。
- T3 使用隔离服务与真实 ACP 审批；Orca 只验 MCP 桥。Multica 0.16.1 拒绝未授权同名 Issue，授权任务重新运行后仍只有一条交付回执，尝试不增加。Studio 重启恢复同一实例和交付，新增尝试和模型请求均为零。
- 返工专项单独计数：首轮集成因缺少 `separator` 参数失败，Runtime 在同一 Run 内返工 1 次，第 2 版通过。合计 4 个成功 Worker、2 次集成、11 次请求。修订后的交付补丁独立重放通过，证据 SHA-256 `2936da1654d4f02084dc4f885b6ce60cd6b3e9cec2f0ec04ebd057e305394c78`。
- 以上直连使用成品对应的验收脚本。后续 `ab19dc5` 增加本地验收的官方变量选项；重建 Runtime 程序摘要一致。新增选项另验离线预检和启动，未计入直连样本。

### 后续本地构建 · 原生密钥来源

本地 `swarmctl` 增加[按通道选择官方变量](model-chain.md#原生-cli-选择官方变量)，与上表候选及 Build 99 内置程序分开计数。macOS arm64 程序 SHA-256 `bcaf110fc69cb06871f2073e0ad3ad61e43c7b2dfcfd70f8aeb4a9a464e4b348`。只提供一个 DeepSeek 官方变量，使用原生 CLI 选项为两端显式选择该变量。在独立实例验证两次启动、相同实例标识、不同启动标识、配置文件不变和零派工。另一次直连 Demo 为 1 Run、2 个并行 Worker、1 次集成；共 6 次请求，2 次正文声明、4 次仅用量，实际档位均未确认。仓外 `evidence.json` 的 SHA-256 为 `0b4557fd4e379153cd05503adc26933ea72fae091b0590e9ce307800a30fb913`。这次没有重打 Studio 配对包或执行远端部署。

### 候选 `0933ec8` 的五入口验收

在 macOS arm64 上，以下五个独立 Run 使用同一程序，SHA-256 `bcaf110fc69cb06871f2073e0ad3ad61e43c7b2dfcfd70f8aeb4a9a464e4b348`。总控与 Worker 显式共用一个官方变量，分别选择 `deepseek-v4-pro` 和 `deepseek-flash`。Studio 使用 `912327f` 的配对包。每个入口均交付 1 Run、2 个并行 Worker、1 次集成，原检出干净，补丁独立重放通过。

|入口|生成请求|报告的推理 Token|仓外 evidence.json 的 SHA-256|
|---|---:|---:|---|
|CLI|6|2555|`0b4557fd4e379153cd05503adc26933ea72fae091b0590e9ce307800a30fb913`|
|T3 Code · ACP|6|1174|`3d9d3e7a89db66a2d54b15407b7e64f41e05e4fc70c18d44cf51e330587c31d4`|
|Orca · MCP（模拟聊天身份）|6|4518|`3cb1a479f7d75acfa81412e2a3f42edb90fa4450995a91e4a33bb8ba55326a6d`|
|Multica · 独立工作区|6|2037|`dabf70a04aba3db69d8ce97fde979688316f08fc2c181b67ade798e89b9c95e8`|
|Studio · Swift 客户端|6|1217|`144a4377ec11e35afd7a75a060bf5d60fcb9f09bbb96fd2a9192e1a1ddfd322a`|

30 次请求中 10 次有正文声明，20 次仅报告用量，均无独立的生效档位证明。另一次 Studio 早期配对 `6da2ea4` 在评审时触发示例的执行限制，未交付，未计入表格。新版示例移除自设的 180 秒目标时限后独立复验成功。单次成功不证明长期稳定性。以上样本不覆盖后续的远端变量选择改动、正式 Bot、Linux 原生或跨机执行。

## 尚未放行

1. 正式宿主与服务端调用记录的独立核对。上游未报告档位时按原生用量或发送记录展示，不影响已验证的代码交付。
2. Orca 正式宿主窗口交互仍待验证。原生 Bot 会话已通过独立验收，详见上文。
3. Studio 前台中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI。
4. Studio 的 Developer ID 签名、公证、Gatekeeper 和正式包安装、卸载。Runtime 平台包的隔离安装检查单独记录。
5. 远端真实模型长任务、常驻服务持续运行和故障接管。
6. 正式 tag、GitHub Release 和外部贡献者从零安装复现。

在这些项目完成前，不能把当前 Alpha 描述为稳定正式版。

## 复验入口

`make schema-check` 需要当前 Python 环境提供 `jsonschema`（支持 Draft 2020-12）。

```sh
make acceptance
make schema-check
make release-check RELEASE_DIR=/new/output
python3 -B integrations/stability_gate.py --series gateway \
  --candidate /path/to/release-output --output /new/gateway-report
python3 -B integrations/test_model_chain.py bin/swarmctl --t3
python3 -B integrations/test_model_chain.py bin/swarmctl --orca
```

每次验收必须使用新的输出目录、自建 Demo 和已核对的成品摘要。`preflight_only=true` 只算源码预检；交叉编译不能替代原生平台验证。真实模型命令另需单独授权和记录。
