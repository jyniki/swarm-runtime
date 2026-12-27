# Runtime 4.0.0-alpha.5 · 开发候选验收

本页按提交记录历史行为；同一 Alpha 中后续候选发生变化时，必须以当前候选的源码和验收为准。早期 Build 样本不能替代当前候选的验证。

生成检查需在 `--confirm` 前传入独立的 `CLIENT_UUID`。`TestDraftInference` 和 `TestStudioInferenceTimeout` 分别核对草稿回执和托管请求头，错误编号在发请求前拒绝。验证方式见[生成检查](model-chain.md)。下列历史包和指纹均不作为本版的发布证明。

完整交付使用自建 Git Demo 和回环模型。运行时使用 `swarm/4`、`native/3` 与本地 `swarm/task-v1`，仅需总控与执行服务；[四字段示例](model-chain.md)不含密钥。

## 双平台与 Studio Build 96 · 2026-12-28

本次只验证 Runtime [`dc355b3827ff1eb227195da73c0fdbcf5bd92c5b`](https://github.com/jyniki/swarm-runtime/commit/dc355b3827ff1eb227195da73c0fdbcf5bd92c5b) 与 Studio `0.10.0-alpha.94` Build 96（`fd466b4355dc6abb6a5af589ddda9ec36bbb6505`）。两个平台通过 Git 取得相同源码，分别运行 `make release-check`，Go 1.26.12。两个命令行程序、两个平台包、两份 CycloneDX 和 Demo 包共七项摘要一致；安装、卸载、重装和解包后运行均有原生平台记录。配对 ZIP 使用临时开发签名，未公证。此记录不证明其他提交或正式发布已通过。

| 成品 | SHA-256 |
|---|---|
| macOS arm64 程序 | `314b89d57074d76983c328e51ae9bef77b7acfe37622ac2c301cf0befed92317` |
| Linux amd64 程序 | `f2d09aaaa800b78a41af7b3e0a9531d37d9d9ac88cc827061f1dea1fd0bc6755` |
| Studio 与 Runtime 配对 ZIP | `df0079359999fed1c2f12cf2d004accbd783fe9eeeaacccb7180906a19aefdbb` |

| 场景 | 实测及边界 |
|---|---|
| 独立交付 | CLI、Studio Swift 桥接、T3 ACP、Orca MCP（模拟聊天身份）、隔离 Multica 各创建一个 Run，两个并行 Worker 成功，一次集成。五份补丁分别重放通过。交付 SHA-256 均为 `7ac37536388d5dae9660ea9840413ab1ae0feac898df6b2b0515175ab93dbb0c`。 |
| 模型配置 | Studio 导出的同一份四字段配置在五个入口分别使用。缺密钥、执行端地址变化或总控模型变化时，预检或策略核对拒绝执行，零派工。正常组共 30 次回环请求。实际供应商生效档位未知。 |
| 会话与取消 | T3 拒绝修订无新增请求，接受修订后复用原 Run，`/new` 产生第二个 Run。Multica 在规划期间取消后无 Worker 和交付。跨端显式关联没有重复执行。 |
| 持续返工 | 固定动作中同一缺口连续出现 17 次，第 18 轮才满足检查，累计 54 次尝试。另一个 Run 在第 5 轮暂停、重启后恢复，第 8 轮取消；再次重启无重派。 |
| 无默认请求上限 | 单个合成 Worker 经本机 stdio 模拟节点发出 257 次回环请求，登记数与路由数一致；同键重投没有新增请求。257 是样本大小。 |
| 额度停止 | HTTP 200 事件流内明确报告额度耗尽，总控组与并行 Worker 组分别在 1、3 次请求后阻塞，均无返工和交付。成功对照为 6 次请求。仅验证模拟错误，不推断账户余额。 |
| 跨机与容量 | [远端验收](remote-acceptance.md)区分固定动作与回环模型；[容量对照](capacity.md)只评估本机小文件样本。 |

## 返工回归测试

`make acceptance` 使用隔离 Git 项目。`TestRepeatedIdenticalFailureEventuallyDelivers` 要求相同缺口和相同检查通过数连续出现四次，第五版同时满足两个检查，只有最终修订的回执和哈希可用于验收。`TestGoalRejectionCycleAndRevisedHistory` 覆盖评审拒绝 A → B → A 后继续排队。`TestChangingPatchWithoutCheckProgressHonoursOnlyExplicitLimit` 要求显式上限为 12 时恰好返工 12 次，仍失败时不能标记交付。

## 历史构建：Runtime 4.0.0-alpha.4

`c48b34f3e06b4c09ac94640de09b927c947266cc` 的 macOS arm64 与 Linux amd64 原生复验使用 Go 1.26.12，七项程序和归档摘要一致。CLI 和 Studio Build 86 分别完成双节点交付；另测两次短断线、临时服务重启与移交，以及客户端离线 48 秒期间评审拒绝后仅重做一项任务。额度信号已达、最终回执丢失时，两次重启后核销原尝试，未放行续调。若信号和回执都丢失，在协调器获知前仍可能有新请求。

CLI、Studio、T3、模拟聊天身份的 Orca MCP 和 Multica 分别完成一个 Run、两个并行 Worker、一次集成，五份补丁均独立重放通过。使用回环模型，不能证明供应商身份、真实额度、正式宿主或当前版本可用。

## 历史构建：Runtime 4.0.0-alpha.3

Runtime `96699626cba11ae3ef0014fa25a5b61414509c0e` 与 Studio `0.10.0-alpha.62` Build 64（`9a47c91dbb8b9af32f3a07e49bffc80e1375ac0c`）通过本地配对验收。Runtime 在 macOS arm64 使用 Go 1.26.12 运行 `make acceptance` 和 `make release-check`。Linux amd64 仅交叉构建。该批次没有 Linux 原生复验、真实模型或正式宿主聊天的证据。应用使用本地开发签名，未公证，Gatekeeper 拒绝。

| 对象 | SHA-256 |
| --- | --- |
| Runtime `SHA256SUMS` | `e9577e0b2fa1e1326ed8c74bd6bada1b74684905fff0631f10446c533be2e71f` |
| macOS arm64 程序 | `aabe6197835350eaac936e5c555437140d15102200e15d76da312902e2f33bcd` |
| Linux amd64 程序 | `99057971162318bbeae2f89349d3b3af1203fbe40e7dc1b8da64399414938772` |
| Studio Build 64 配对 ZIP | `e6c32901fd0b44bd806f68dc4fe915b77b5f38adf2a1f55b39d5507f6f3567c7` |

CLI 和四个平级工作台分别使用 Studio 导出配置，每次完成 1 个 Run、2 个并行 Worker、1 次集成。五份补丁均在空仓独立重放通过。CLI、Studio 桥接、T3 及模拟聊天身份的 Orca MCP 使用 `4c2866e` 的验收脚本。Multica 在独立工作区使用 `9669962` 的脚本，默认配置无效，指定文件有效。两批 macOS 程序逐字节相同。新配对包另验应用退出期间交付，恢复后新增尝试和请求均为 0。

### Build 64 自主执行专项

以下四项独立运行，均使用配对包内的程序、临时 Git 仓库和回环服务。返工产生的尝试不计入正常交付基线。上游实际生效的推理强度未知。

| 场景 | 观察结果 |
| --- | --- |
| 集成失败后修正 | 首版缺少 `separator` 参数。总控收到检查结果并重规划，同一 Goal v1 在执行修订 2 复验通过。共 4 次 Worker 执行、2 次集成，只有后一次通过。 |
| 重复相同失败 | 第二次仍缺少同一参数，以 `no progress` 阻塞。无评审、交付哈希或补丁。 |
| 评审拒绝 | 首版检查已通过，仅序列化任务需要修改。复用另一个任务，累计 3 次 Worker 执行、2 次集成，重新检查并评审。 |
| Studio 追问 | 交付后询问检查结果，1 次额外总控请求，无工具。回答引用 `check:verify`，尝试 ID、修订和交付哈希不变，未自动验收。 |

复验入口见[模型验收](model-chain.md)、[Multica 指定文件](multica.md#使用-studio-导出的配置)和[跨端回执](turns.md#复验)。`--execute` 使用调用者指定的上游；本次使用本机模拟服务，没有向外部供应商发请求。

## 历史构建：Runtime ea774ff

该次双端程序验收使用 Runtime [`ea774ff76546f9dfbff136082b8bc65023ac05b2`](https://github.com/jyniki/swarm-runtime/commit/ea774ff76546f9dfbff136082b8bc65023ac05b2)。[托管预演](https://github.com/jyniki/swarm-runtime/actions/runs/51920049039)的 Linux amd64 清单和远端从 Git 独立构建的七项制品一致，Go 1.26.12。该清单 `SHA256SUMS` 的 SHA-256 为 `7da96085ce90997238257c29712537b54957075f7e1f6820f3d080e3ffb53248`。这些摘要只标识本批制品，不包括后来修改的验收脚本。

| 程序 | SHA-256 |
| --- | --- |
| macOS arm64 | `46080182cf8d30a8dbd79f4e1c94a859c71a8009559bfbf9f82e8338ad0e68ed` |
| Linux amd64 | `65b18927fc2f681ed7144d82f53dda3948a5182ab03545a87701f61a464a2fe4` |

## Studio Build 43 配对程序

Studio `0.10.0-alpha.41` Build 43（`734d732a296326779974277d91a9ed4ee439174a`）配对上述 Runtime。配对 ZIP SHA-256 为 `01588d7e1fd57bcb41a48feb8494e6863b3b9a0235880c633b3ce959990159aa`，仅本机开发签名。

- 单个合成 Run 完成 2 个 Worker 和 1 次集成，执行窗口重叠 547.185 ms。6 次回环请求，交付补丁可复验，重启新增请求和尝试均为 0。固定动作的 SSH 恢复另验，未调用供应商模型。
- 用上述程序复验[跨机三仓脚本](bundle.md)：正常交付和故意契约冲突各有一份远端回执。首次清理由于标记允许同组写入而被拒绝，按任务及 Git 引用核对后清理。限制初始化子进程的文件权限后，独立样本自动回收通过。另在真实 SSH 初始化完成后模拟丢弃响应，核对 0 个任务、0 份回执、0 次派工，确认临时目录移除。此项是验收脚本的恢复测试，不证明持续网络可用性。

## 历史构建：Runtime 431f917

Runtime [`431f9177995a981fe01435e750708b1f3b700a26`](https://github.com/jyniki/swarm-runtime/commit/431f9177995a981fe01435e750708b1f3b700a26) 在 macOS arm64 与 Linux amd64 分别原生通过 `make release-check`（含 `make acceptance`），Go 1.27.5。输入摘要 `cede63845a3e75c4381b5a0edffcf6914b9769a63f5f251f3d5a10f2310363ea`，七项产物逐项一致。macOS `SHA256SUMS` 摘要 `e4838157851c3f69442712d439c1b6fd53430c302bf68fae59706060664a2873`。与下面的配对提交相比，程序、平台包和 SBOM 未变化；离线 Demo 因并行检查更新，摘要为 `d6d2fddc1ab914505c6b2ee1e23ca41fcc2ca1af9ae6899ea92309a1c0e3388a`。独立主机的检查记录不同。见[远端验收](remote-acceptance.md)。

## Studio Build 41 配对程序

Studio `0.10.0-alpha.39` Build 41（`f2661314c56691d2a4da3e07254a9d38fdd8e845`）配对 Runtime `431f917`。本地开发签名的 macOS arm64 配对 ZIP SHA-256 为 `7734453c391e30fea27a5c6aa994737f9c7730732d6d4fdfa50973d6a421f87a`。内置程序与下方 Build 40 的 macOS 程序逐字节一致。

- 工作区驱动自建 Go Demo，6 次回环生成，2 个 Worker 的执行窗口重叠 570.378 ms。独立副本应用交付补丁后通过 Go 测试，原检出干净。重启后同一 Run、5 条尝试及交付摘要不变，新增尝试和请求均为 0。
- 独立 SSH 恢复演练使用固定动作，隧道续期、服务重启、移交、撤权、只读和恢复后仍是同一个 Run，3 条执行尝试，0 次模型请求。另用隔离的原生窗口和回环服务验证交付重读、版本冲突及撤权，0 次写请求。以上不代表真实模型、正式签名或前台输入验收。

## Studio Build 40 配对程序

原配对为 Runtime `52678c94bbd8fb7e5a77a95acb5b5a559890fa33` 与 Studio Build 40 `47d0e412298f317e3bce1ef9ee21e66bb09a7cce`。本机 `make verify` 和 `make release-check` 通过（包含 `make acceptance`），Go 1.27.5，macOS arm64 原生，Linux amd64 交叉构建。源码输入摘要 `dbbef64a858e4205083c668cea90042e2ec70c3f93dc8edfce1835b43a07fb2b`，`SHA256SUMS` 摘要 `4db4bc98005697673cca0405a8601e60682fa643d760ea8fc9f8e57175b42ed9`。

```text
swarmctl-darwin-arm64             78680c9e2de4756447a6f6d920f376d1d7240537a03bc0f4cffb37ac500b54e6
swarmctl-linux-amd64              c671ce5bae79ed81a03d83bb3c15d4d649dc6a30a6f33448b858b11b59ab8601
swarm-runtime-darwin-arm64.tar.gz ef14163fd54270924e9d2aab42e319bac9e9ef2744bb2adc3767cdbc01e4e0a9
swarm-runtime-linux-amd64.tar.gz  4c5bcae4fcf885b0f055bd0809c3d5cb19e65b47dc829fcc9fa1aac18dcfafaa
swarm-native-demo.tar.gz          15ebfd4eeb924505779df8c2d6a802961a25f746ffd68ff6dc930af1a3dae84a
```

配对 ZIP SHA-256 `7164fdb40c00dee359f936c6328c034a558b9ad4b8b11bdff049f0d2848c178a`。8 秒回环生成在修复前第 7 秒超时，修复后通过。托管 Responses 延迟 10.5 秒后成功，仅 1 次请求。SSE 续读 257 条，未新增 Run 或尝试。合成服务另验 1 Run、2 个并行 Worker、1 次集成，副本补丁通过测试，重启未重发。该候选没有真实模型生成或正式签名证据。

## 历史配对：Runtime d0f10e4

Studio Build 40 首次配对此提交时真实 DeepSeek 目录返回 2 项，单次生成超时，未重发。此结果不适用于当前候选。以下历史记录也只对应各自的配对包。

| 对象 | 标识 | 本批验证范围 |
| --- | --- | --- |
| Runtime | [`d0f10e4ec7abedaa086391c497f5ed154ec3272f`](https://github.com/jyniki/swarm-runtime/commit/d0f10e4ec7abedaa086391c497f5ed154ec3272f) | 本机 `make acceptance` 与 `make release-check` 全绿；macOS arm64 原生包、Linux amd64 交叉包、SBOM、Demo、安装/卸载/重装与同版恢复均通过 |
| Studio | `0.10.0-alpha.34` Build 36 · `8a8bf3eac6cf8211ecb566a6a2c5f73fdb6e0c1e` | 独立 Studio 检出完成 Swift/Python 回归、项目发现离屏回归、Runtime 配对、SSE 重连与隔离安装；真实模型和 Developer ID 公证仍单列为待验 |
| Studio | `0.10.0-alpha.36` Build 38 · `1422a730f41b89a2ad34b9f11af4b443e0682eea` | 同一 Runtime 配对 ZIP SHA-256 `ce0fa3362aa3195579760dfd0d7a3202e5d1d6b6304c71e8acddf082a8555252`。合成服务完成 1 Run、2 个并行 Worker、1 次集成，补丁副本测试通过，重启新增尝试和请求均为 0 |
| Studio | `0.10.0-alpha.37` Build 39 · `3a791bc22d928c26ba074393b6f30d537d7e9bc4` | 配对 ZIP SHA-256 `ceabc8023f054a24221fe66eb35b38672b0d38596ebae2137d24035d171cbb2b`。实连续读 257 条事件，无新增 Run 或尝试；另以合成服务完成 1 Run、2 个并行 Worker 和 1 次集成，重启未重复派工 |

Runtime 和 Studio 分别使用各自的干净检出。复验历史批次时请固定完整提交，即使版本号相同也不要复用其他提交的回执。

本次本机候选目录的 `local-check.json` 为 `preflight_only=false`，源码输入摘要为 `562d47c05440fe563635e6b5c0d0517ddd78b4c84fa50d02bb4f873158f54fa0`，Go 为 `go1.27.5 darwin/arm64`。成品摘要如下：

```text
swarmctl-darwin-arm64             e37eeebb5b9f237c97117d1867babf3bac381027c0006eb8afda05b99d28dd0b
swarmctl-linux-amd64              313b0f23f4cdb639db3c12d8f7cb053bac957a90fdbae70f67f8eb6242c1a1e2
swarm-runtime-darwin-arm64.tar.gz f539d353b316f058faa0a0215e5d2cb6be06be81245ac1eb3cb9d0d951e657df
swarm-runtime-linux-amd64.tar.gz  2e5ca5daf9e5205c87b659c2dd514377ae3455b03f903b2374c521b929fd49fb
swarm-native-demo.tar.gz          15ebfd4eeb924505779df8c2d6a802961a25f746ffd68ff6dc930af1a3dae84a
```

Linux amd64 在本机只做交叉构建与包内容验证，未冒充 Linux 原生执行；需要原生宿主时按[远端验收](remote-acceptance.md)单独记录。

## 历史批次说明

以下条目保留用于追溯，不能替代上面的当前候选证据，也不能用于判断当前成品是否通过。

- macOS arm64 和 Linux amd64 使用 Go 1.27.5，源码输入摘要 `e0b55801b43b9f3d9816e6adc0808a915bf86753a5eb62d0469813140b0d767c`。两个程序、两个归档、两个 SBOM 和 Demo 共七项成品摘要一致。Linux 端直接从 Git 检出。两端的宿主记录各不相同，详见[远端验收](remote-acceptance.md)。
- 本批 macOS 构建的 `SHA256SUMS` 文件摘要为 `0e5015dc6ff53a41039b0fd893efe27f9c5c9a2340f54f91a5850a36f3c67e7f`；配对 ZIP 的 SHA-256 为 `3b14a7c55df1d14d5610013c3bb99013ea64320e40ba26cb0f5f0938fb060444`。没有正式 Developer ID 签名、公证或 GitHub Release。
- [网关验收](stability-gate.md)正常对照、13 项回放、5 项故障和 2 项 429 对照通过。规划发送 `medium`，两名 Worker 各两次发送 `high`，评审发送 `high`。这是一次合成任务的发送记录，不是固定档位，也不能证明供应商实际生效档位。
- Studio 的 257 条事件重连没有新增 Run 或尝试。用 `Packaging/managed_live.py --synthetic` 驱动内置程序，两个 Worker 时间重叠，补丁在独立副本通过 Go 测试。移动应用并恢复原实例后，尝试 ID 与交付哈希一致，新增派工与请求均为 0。该项未操作前台窗口。
- 前批单独记录（Studio `b7a625e`、Runtime `602b9f5`，不计入本次验包）：Swift 核心和配套程序直连 `https://api.deepseek.com/v1`，查询到两个模型。对 `deepseek/deepseek-flash` 发起一次独立生成，固定请求上限为 64 token，结果为 `generated`。未创建实例；缺少总控时仍拒绝建项。该结果不能证明双端任务或原生窗口操作。
- Build 27 的 99 项 Swift 测试通过（`b7a625e` 至 `902446e` 仅文档变更）。实例、版本、协议、绑定和策略共七种异常场景只访问 `/v1/health`。Go 管理客户端及 Multica Profile 另验版本缺失、旧版、未来版本，均无业务请求。健康和诊断 JSON Schema 同样只接受当前发行版本。
- 评审拒绝专项独立完成 1 次返工，复用 1 项成果，总计 3 次 Worker 执行、2 次集成，不计入下方正常样本。
- 配对验收中，四次 Worker 请求均为目标 `medium`、发送 `high`、回环服务声明 `low`。两次总控生成没有服务声明，明确记录 `unknown`。重启后按次核对记录。详见[服务声明边界](model-chain.md#服务报告的生效档位)。

## 能力与复验方式

| 范围 | 已核对的行为 | 复验 |
| --- | --- | --- |
| 安装与恢复 | 拒绝旧版与未绑定发行版本的安装头，原状态库内容不变；同版重启、回执去重、Git 交付 | `make acceptance` |
| 模型路由 | 两通道配置与模型 API Key 隔离，旧字段拒绝，策略漂移、任务判档和三类 429；判档零额外请求 | `python3 -B integrations/test_native_routes.py bin/swarmctl` |
| 故障 | 总控、执行、评审、模型错配及连接中断；另测额度、限流和单次返工 | [故障复验](model-chain.md#正式模型验收前的故障检查) |
| 公开契约 | 六类公开响应结构、错误码和脱敏字段 | [独立 schema 检查](../CONTRIBUTING.md) |
| Studio 本机配置 | 双服务预览、目录、错误绑定、只读授权与基线变化；核对配置不启动任务 | `python3 -B integrations/test_studio_setup.py bin/swarmctl` 与 Studio `Packaging/integration.py` |

## CLI 与四个独立工作台

以下五个入口使用 [Build 40 配对程序](#studio-build-40-配对程序)清单中的 `swarmctl-darwin-arm64`。CLI、T3、Orca 和 Multica 用 `431f917` 的验收逻辑复测；Studio 按 Build 40 配对回执中的两组时间独立计算。五个 Run ID 不同，各入口可单独使用。CLI 正常对照后，13 项回放、5 项故障、2 项 429 对照均通过。重叠指 Worker 尝试的执行窗口，不推断模型供应商的并发情况。Build 41 的独立复验见[上方记录](#studio-build-41-配对程序)。

所有行使用回环模拟模型，每行 1 个独立 Run、2 个并行 Worker、1 次集成、6 次生成。CLI、T3、Orca 和 Multica 使用相同区间任务，交付哈希 `7ac37536388d5dae9660ea9840413ab1ae0feac898df6b2b0515175ab93dbb0c`。Studio 使用独立 Go 项目，交付哈希 `9621e382da7ec1959d686374564aa16ed7086f63f744bda04770fa3577479a8e`。

| 入口 | 运行边界与 Worker 重叠时间 | 复验 |
| --- | --- | --- |
| CLI | 正常对照 1144.380 ms | `python3 -B integrations/stability_gate.py --series gateway --candidate "$CANDIDATE" --output "$REPORT/gateway"` |
| Studio | 内置 Runtime，工作区逻辑驱动 588.731 ms | 在 Studio 检出中运行 `python3 -B Packaging/managed_live.py --synthetic --app "$APP" --runtime-source "$RUNTIME_SOURCE" --runtime-commit "$RUNTIME_COMMIT" --output "$REPORT/studio"` |
| T3 | 临时 T3 ACP 宿主 1156.520 ms | `python3 -B integrations/test_model_chain.py bin/swarmctl --t3` |
| Orca | MCP 与模拟聊天身份 958.376 ms | `python3 -B integrations/test_model_chain.py bin/swarmctl --orca` |
| Multica | 隔离 v0.16.1 服务与原生 Profile 405.228 ms；未授权同名任务零派工，重跑未新增尝试 | `SWARM_TEST_BIN=bin/swarmctl python3 -B integrations/multica/lab.py /path/to/multica --goal` |

复核成品时将 `bin/swarmctl` 替换为 `$CANDIDATE/swarmctl-darwin-arm64`。`CANDIDATE` 指向本机完整发布检查目录；`APP` 指向从配对 ZIP 解压、旁边带 `pair.json` 的应用。`RUNTIME_SOURCE` 和 `RUNTIME_COMMIT` 应与待测包 `pair.json` 中的 Runtime 完整提交相符。`REPORT` 是仓库外的报告目录，子目录必须未使用。

Orca 固定动作 Demo 在隔离身份下检查了安装清单和无上下文拒绝。模拟身份与外部终端不能代替实际 Bot 的两次聊天切换。其余放行条件见[当前发布记录](release-4.md#尚未放行)。
