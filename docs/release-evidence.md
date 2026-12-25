# Runtime 4.0.0-alpha.2 · 本地开发验收

本页区分回环模拟和配置端点实连证据。实连样本只向已选服务端点发模型请求，并用自建 Git Demo；未独立核验的模型来源或推理强度保持未知。运行时使用 `swarm/4`、`native/3` 与本地 `swarm/task-v1`，仅需总控与执行服务；[四字段示例](model-chain.md)不含密钥。

## 当前候选 · Runtime `a95187b`

- macOS arm64 `make release-check` 和 `rt_dev` Linux amd64 原生构建均通过。两端来自同一 Git 提交，输入摘要为 `6e37256d775c4930942c5cc326ef472995266b866fe1b3617f6543f6252edcfa`，7 项成品 SHA-256 完全一致。rt_dev 直接从 Git 获取源码；未从本机上传构建包。
- 与 Studio `3d72498` Build 24 的配对包通过签名、身份及 Runtime 摘要检查。Studio 的隔离托管 Demo 使用本机 Jcode Magpie 配置作为总控端点、DeepSeek 服务商 API Key 作为 Worker 端点，完成 1 Run、2 个并行 Worker、1 次集成、8 次已确认请求。Go 检查通过，原检出干净；服务重启后恢复同一交付，新增请求和派工为 0。Run `692f0a0f4ee37a404db3d327` 的交付补丁 SHA-256 为 `985564d19ca7e9626faf986d76616f2c048257a865e955adeecb13bee537a368`。
- 证据使用 `models: configured`。本机网关的上游模型来源未独立核实；生效推理强度为 `unknown`。这条样本证明指定配置的 Studio 管理链路可以交付，不证明供应商归属、实际推理强度或长期稳定性。

## 验收对象

| 对象 | 标识 | 适用范围 |
| --- | --- | --- |
| Runtime | `a5787489c6660400eba8896f6a7b26a078cd50ce` | [PR #17](https://github.com/jyniki/swarm-runtime/pull/17) 的程序及回环模型链路 |
| Studio | `0.10.0-alpha.15` Build 17 · `8b9c675965b1078c70cb0bfd82136c76f5ef3e68` | 独立客户端，macOS arm64 本机开发签名 |
| 发行预演 | [GitHub Actions](https://github.com/jyniki/swarm-runtime/actions/runs/51706920316) | Linux 与 macOS 验证，未上传正式发行版 |

记录只对表中的提交有效。自己构建时以实际检出和该批校验清单为准。即使版本号相同，也不能用这里的摘要为另一提交放行。Runtime 无需安装 Studio；以下客户端检查单独执行。

- Studio 通过 78 项 Swift 测试、21 个离线场景和 5 项本机设置实连。恢复时重放 257 个事件，未新建 Run 或尝试。
- 配对包解压后复核签名、程序和 `pair.json`。同一 Demo 的手填和四字段 JSON 配置生成一致预览，未创建实例。方案选择与新建项目权限相互独立；只读项目不携带模型绑定。
- 模型服务测试只在回环环境验证。模型目录、单通道短回复、工具调用和完整交付是不同检查；任一前置检查成功都不能代替下一项。

## 能力与复验方式

| 范围 | 已核对的行为 | 复验 |
| --- | --- | --- |
| 安装与恢复 | 拒绝旧证据头，原状态库内容不变；同版重启、回执去重、Git 交付 | `make acceptance` |
| 模型路由 | 两组配置与密钥隔离，旧字段拒绝，策略漂移、任务判档和三类 429；判档零额外请求 | `python3 -B integrations/test_native_routes.py bin/swarmctl` |
| 故障 | 总控、执行、评审、模型错配及连接中断；另测额度、限流和单次返工 | [故障复验](model-chain.md#正式模型验收前的故障检查) |
| 公开契约 | 六类公开响应结构、错误码和脱敏字段 | [独立 schema 检查](../CONTRIBUTING.md) |
| Studio 本机配置 | 双服务预览、目录、错误绑定、只读授权与基线变化；核对配置不启动任务 | `python3 -B integrations/test_studio_setup.py bin/swarmctl` 与 Studio `Packaging/integration.py` |

## CLI 与四个独立工作台

样本对应 `a578748` 的 macOS arm64 程序（Go 1.27.5，SHA-256 `43859c970ffc83e5bb0fb18b95e5b6368016f5fcc46fb8bbf851a67b1cfd32cb`）。隔离用户目录匿名检出该提交后，冷构建得到相同摘要，`go install`、合成 CLI Demo 与补丁复验通过。每行独立创建 1 个 Run，完成 2 个 Worker、1 次集成、4 轮判档和 6 次生成。Codex、Jcode 使用真实 CLI，模型上游为回环模拟服务。各自的交付哈希为 `7ac37536388d5dae9660ea9840413ab1ae0feac898df6b2b0515175ab93dbb0c`。

| 入口 | 运行边界 | 复验（从 Runtime 根目录执行） |
| --- | --- | --- |
| CLI | 命令行独立交付 | `python3 -B integrations/test_model_chain.py bin/swarmctl` |
| Studio | Swift Bridge，不含前台操作 | `python3 -B integrations/test_model_chain.py bin/swarmctl --studio-dir /path/to/swarm-studio` |
| T3 | 临时 ACP 宿主 | `python3 -B integrations/test_model_chain.py bin/swarmctl --t3` |
| Orca | MCP 与模拟聊天身份 | `python3 -B integrations/test_model_chain.py bin/swarmctl --orca` |
| Multica | 隔离 v0.16.1 服务、独立工作区与原生 Profile；拒绝未授权同名任务，重跑不重复派工 | `SWARM_TEST_BIN=bin/swarmctl python3 -B integrations/multica/lab.py /path/to/multica --goal` |

另验 Multica 规划期间取消，未启动 Worker、未交付；跨端接续使用三个独立 Run，显式关联不重复派工，单次取消仅停止目标 Run。

目录可见不代表上游支持指定接口或档位。`effective_effort` 与费用缺失时分别保留 `unknown` 和 `null`。Linux 原生构建与恢复记录见[远端验收](remote-acceptance.md)。真实推理、正式宿主和签名分发见[尚未放行](release-4.md#尚未放行)。
