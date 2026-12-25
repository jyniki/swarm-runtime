# Runtime 4.0.0-alpha.2 · 本地开发验收

本页区分回环模拟和配置端点实连证据。实连样本只向已选服务端点发模型请求，并用自建 Git Demo；未独立核验的模型来源或推理强度保持未知。运行时使用 `swarm/4`、`native/3` 与本地 `swarm/task-v1`，仅需总控与执行服务；[四字段示例](model-chain.md)不含密钥。

## 验收对象

| 对象 | 标识 | 本批验证范围 |
| --- | --- | --- |
| Runtime | [`3e27386b02a82b0b8d9af4fef836de72bd8bf5df`](https://github.com/jyniki/swarm-runtime/commit/3e27386b02a82b0b8d9af4fef836de72bd8bf5df) | [双平台 CI](https://github.com/jyniki/swarm-runtime/actions/runs/51780661618)、[安全检查](https://github.com/jyniki/swarm-runtime/actions/runs/51780661640)、两台主机各自执行 `make release-check` |
| Studio | `0.10.0-alpha.22` Build 24 · `32609165675985e3f1786e75f7de63538c916e6a` | macOS arm64 本机开发签名、配对、隔离安装与重装、回环交付、SSH 恢复 |

只对上述提交和成品有效。Runtime 和 Studio 分别使用各自的干净检出。复验本批时请固定完整提交，即使版本号相同也不要复用其他提交的回执。

- macOS arm64 和 Linux amd64 使用 Go 1.27.5，源码输入摘要 `e243cb650bc7d6923087db898c72a89297eed87c87a4c905b42be3088d5ffe0e`。两个程序、两个归档、两个 SBOM 和 Demo 共七项成品摘要一致。Linux 端直接从 Git 检出。两端的宿主记录各不相同，详见[远端验收](remote-acceptance.md)。
- 本批 macOS 构建的 `SHA256SUMS` 文件摘要为 `220fb4b4d54e9bbdc2f0b1aa0835c446da48a939f7d3aa340ac24a6dd3422c65`；配对 ZIP 的 SHA-256 为 `ab51f6ac176fa4ea7de2171f2840c5343364f69f824918996a70f5c0642d23ad`。没有正式 Developer ID 签名、公证或 GitHub Release。
- [网关验收](stability-gate.md)正常对照、13 项回放、5 项故障和 2 项 429 对照通过。规划发送 `medium`，两名 Worker 各两次发送 `high`，评审发送 `high`。这是一次合成任务的发送记录，不是固定档位，也不能证明供应商实际生效档位。
- Studio 的 257 条事件重连没有新增 Run 或尝试。用 `Packaging/managed_live.py --synthetic` 驱动内置程序，两个 Worker 时间重叠，补丁在独立副本通过 Go 测试。移动应用并恢复原实例后，尝试 ID 与交付哈希一致，新增派工与请求均为 0。该项未操作前台窗口。

## 能力与复验方式

| 范围 | 已核对的行为 | 复验 |
| --- | --- | --- |
| 安装与恢复 | 拒绝旧证据头，原状态库内容不变；同版重启、回执去重、Git 交付 | `make acceptance` |
| 模型路由 | 两组配置与密钥隔离，旧字段拒绝，策略漂移、任务判档和三类 429；判档零额外请求 | `python3 -B integrations/test_native_routes.py bin/swarmctl` |
| 故障 | 总控、执行、评审、模型错配及连接中断；另测额度、限流和单次返工 | [故障复验](model-chain.md#正式模型验收前的故障检查) |
| 公开契约 | 六类公开响应结构、错误码和脱敏字段 | [独立 schema 检查](../CONTRIBUTING.md) |
| Studio 本机配置 | 双服务预览、目录、错误绑定、只读授权与基线变化；核对配置不启动任务 | `python3 -B integrations/test_studio_setup.py bin/swarmctl` 与 Studio `Packaging/integration.py` |

## CLI 与四个独立工作台

本批以 macOS arm64 的 `swarmctl`（SHA-256 `e413e1297ac4cf3cb094da1249b0cd80a101877467fe01a1cd06b7a32f1fee67`）独立运行五个入口。所有行使用回环模拟模型，每行 1 个独立 Run、2 个并行 Worker、1 次集成、6 次生成。CLI、T3、Orca 和 Multica 使用相同区间任务，交付哈希 `7ac37536388d5dae9660ea9840413ab1ae0feac898df6b2b0515175ab93dbb0c`。Studio 使用独立 Go 项目，交付哈希 `9621e382da7ec1959d686374564aa16ed7086f63f744bda04770fa3577479a8e`。

| 入口 | 运行边界 | 复验 |
| --- | --- | --- |
| CLI | 正常对照与失败对照 | `python3 -B integrations/stability_gate.py --series gateway --candidate "$CANDIDATE" --output "$REPORT/gateway"` |
| Studio | 配对应用内置 Runtime，工作区逻辑驱动 | 在 Studio 检出中运行 `python3 -B Packaging/managed_live.py --synthetic --app "$APP" --runtime-source "$RUNTIME_SOURCE" --runtime-commit "$RUNTIME_COMMIT" --output "$REPORT/studio"` |
| T3 | 临时 T3 ACP 宿主 | `python3 -B integrations/test_model_chain.py bin/swarmctl --t3` |
| Orca | MCP 与模拟聊天身份 | `python3 -B integrations/test_model_chain.py bin/swarmctl --orca` |
| Multica | 隔离 v0.16.1 服务、独立工作区与原生 Profile | `SWARM_TEST_BIN=bin/swarmctl python3 -B integrations/multica/lab.py /path/to/multica --goal` |

`CANDIDATE` 指向本机完整发布检查目录；`APP` 指向从配对 ZIP 解压、旁边带 `pair.json` 的应用。`RUNTIME_SOURCE` 和 `RUNTIME_COMMIT` 指向表中 Runtime 的干净检出和完整提交号。`REPORT` 是仓库外的报告目录，子目录必须未使用。

Orca 固定动作 Demo 另验了当前安装清单和真实 CLI 的无上下文拒绝，零派工。模拟身份与外部终端不能代替实际 Bot 的两次聊天切换。其余放行条件见[当前发布记录](release-4.md#尚未放行)。

## 前一批配置端点实连（不计入本批） · Runtime `a95187b`

- macOS arm64 `make release-check` 和 `rt_dev` Linux amd64 原生构建均通过。两端来自同一 Git 提交，输入摘要为 `6e37256d775c4930942c5cc326ef472995266b866fe1b3617f6543f6252edcfa`，7 项成品 SHA-256 完全一致。rt_dev 直接从 Git 获取源码；未从本机上传构建包。
- 与 Studio `3d72498` Build 24 的配对包通过签名、身份及 Runtime 摘要检查。Studio 的隔离托管 Demo 使用本机 Jcode Magpie 配置作为总控端点、DeepSeek 服务商 API Key 作为 Worker 端点，完成 1 Run、2 个并行 Worker、1 次集成、8 次已确认请求。Go 检查通过，原检出干净；服务重启后恢复同一交付，新增请求和派工为 0。Run `692f0a0f4ee37a404db3d327` 的交付补丁 SHA-256 为 `985564d19ca7e9626faf986d76616f2c048257a865e955adeecb13bee537a368`。
- 证据使用 `models: configured`。本机网关的上游模型来源未独立核实；生效推理强度为 `unknown`。这条样本证明指定配置的 Studio 管理链路可以交付，不证明供应商归属、实际推理强度或长期稳定性。
