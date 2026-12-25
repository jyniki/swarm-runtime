# Runtime 4.0.0-alpha.2 · 本地开发验收

本批使用自建 Git Demo、`swarm/4`、`native/3` 与本地 `swarm/task-v1`。运行时仅需总控与执行服务；[四字段示例](model-chain.md)不含密钥。下列检查不调用外部推理服务。

## 能力与复验方式

| 范围 | 已核对的行为 | 复验 |
| --- | --- | --- |
| 安装与恢复 | 拒绝旧证据头，原状态库内容不变；同版重启、回执去重、Git 交付 | `make acceptance` |
| 模型路由 | 两组配置与密钥隔离，旧字段拒绝，策略漂移、任务判档和三类 429；判档零额外请求 | `python3 -B integrations/test_native_routes.py bin/swarmctl` |
| 故障 | 总控、执行、评审、模型错配及连接中断；另测额度、限流和单次返工 | [故障复验](model-chain.md#正式模型验收前的故障检查) |
| 公开契约 | 六类公开响应结构、错误码和脱敏字段 | [独立 schema 检查](../CONTRIBUTING.md) |
| Studio 本机配置 | 双服务预览、目录、错误绑定、只读授权与基线变化；核对配置不启动任务 | `python3 -B integrations/test_studio_setup.py bin/swarmctl` 与 Studio `Packaging/integration.py` |

## CLI 与四个独立工作台

样本对应 `32a4439` 的 macOS arm64 程序（Go 1.27.5，SHA-256 `97f4b11b7fa6c0cde28da68c78be9ceb33d387e330ac35b787fba4acafad6c7b`）。隔离用户目录匿名检出该提交后，冷构建得到相同摘要，`go install`、合成 CLI Demo 与补丁复验通过。每行独立创建 1 个 Run，完成 2 个 Worker、1 次集成、4 轮判档和 6 次生成。Codex、Jcode 使用真实 CLI，模型上游为回环模拟服务。各自的交付哈希为 `7ac37536388d5dae9660ea9840413ab1ae0feac898df6b2b0515175ab93dbb0c`。

| 入口 | 运行边界 | 复验（从 Runtime 根目录执行） |
| --- | --- | --- |
| CLI | 命令行独立交付 | `python3 -B integrations/test_model_chain.py bin/swarmctl` |
| Studio | Swift Bridge，不含前台操作 | `python3 -B integrations/test_model_chain.py bin/swarmctl --studio-dir /path/to/swarm-studio` |
| T3 | 临时 ACP 宿主 | `python3 -B integrations/test_model_chain.py bin/swarmctl --t3` |
| Orca | MCP 与模拟聊天身份 | `python3 -B integrations/test_model_chain.py bin/swarmctl --orca` |
| Multica | 隔离 v0.16.1 服务、独立工作区与原生 Profile；拒绝未授权同名任务，重跑不重复派工 | `SWARM_TEST_BIN=bin/swarmctl python3 -B integrations/multica/lab.py /path/to/multica --goal` |

目录可见不代表上游支持指定接口或档位。`effective_effort` 与费用缺失时分别保留 `unknown` 和 `null`。Linux 原生构建与恢复记录见[远端验收](remote-acceptance.md)。真实推理、正式宿主和签名分发见[尚未放行](release-4.md#尚未放行)。
