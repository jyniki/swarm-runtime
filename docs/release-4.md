# Swarm Runtime 4.0.0-alpha.1 · 当前开发候选

当前协议是 `swarm/4`。Runtime 与 Studio 独立构建、独立发版；当前候选只支持全新空目录安装和同版恢复。协议、配置、SQLite 状态、授权、证据或模型绑定不匹配时直接拒绝业务访问和派工，不迁移、不覆盖、不隐式降级。

## 当前候选

| 产品 | 当前审查对象 | 状态 |
|---|---|---|
| Runtime | `fix/acp-current` · `7a0f2b989122845b301d3d4e93eee9a0c82098f6` · `outputs/runtime-7a0f2b9/local-check.json` | 本机 `make acceptance`、归档权限和清单核验、原生发布复验、Studio 生命周期实连和当前协议门禁通过；Linux 原生 `rt_dev` 证据仍需按此提交复验 |
| Studio | `fix/studio-current` · `b15ac78f32895def766864cb7dac02128078f1da` · 配对包 `Swarm-Local-7a0f2b9-b15ac78` | 本机 Swift、停服竞态回放、恢复中心实连、生命周期验收、真实模型 Go Demo 和带 Runtime 摘要的临时签名打包通过 |
| 公开仓库 | `jyniki/swarm-runtime:main` · `7365f97d271a9eac8e9e41111111056a8ff36191` | [Draft PR #4](https://github.com/jyniki/swarm-runtime/pull/4) 已创建，保持未合并 |

按 `SHA256SUMS` 验证 `local-check.json` 和解包后的二进制，要求 `preflight_only=false`。Studio 的 `SwarmRuntimeSHA256` 必须匹配同批 macOS 成品。交叉编译不代表 Linux 原生验证。发布流程要求 [Linux 构建及 macOS 同批原生复验](release.md#复验同一批成品)，托管作业通过前不能据此宣称已放行。当前提交的托管 CI、`rt_dev` 原生安装、真实模型与跨机门禁需要单独复验。`outputs/runtime-7a0f2b9` 的 `SHA256SUMS` 摘要为 `b349d2229eb6534e6cb8dfff7199c4971acd135384fc4eb823c4f8ccdfb9067b`；该目录只用于本机审查，未上传或发布。

## 已有验证记录（按各自构建归档）

- `go test -race ./...`、完整 `make acceptance`、故障注入、目标预算、回执恢复、候选 Git 传递、MCP、Orca 桥、Multica 读写边界、SBOM 和解包冒烟通过。
- Magpie 固定路由：Codex → `group/swarm-controller` → `openai/gpt-6.3-astra`；Jcode → `group/swarm-worker` → `deepseek/deepseek-flash`。两组均使用 `jevgo/jev-latest`、`effort=auto`、`stays=turn`、`routing=order`。
- 模型响应必须有可验证终态和对应内容。HTTP 200、单独响应标识、空文本、空工具调用、截断、模型冲突或错误事件都不能放行；失败回合和未确认回合禁止自动重发。
- 工作台快照不暴露上游原始请求和响应标识。当前阻塞通过 `blocking_attempt` 绑定本修订、本代次和失败尝试；未知结果不反推原因。
- Studio 对 403 授权拒绝、503 结果未知、429 `budget_exhausted` 分别处理。授权撤销、只读降权或 Git 基线变化时不查询旧回执，不保留旧项目视图。Studio 关闭只断开观察；空闲停止和同版恢复均核对实例绑定、配置、授权、Git 基线和启动代次，不创建新 Run。
- 本机真实模型已经分别验证 CLI、临时 T3 ACP、Studio 原生桥、Orca 模拟聊天身份、Multica 隔离 Profile，以及自动返工专项。每个正常入口均为 1 Run、2 个并行 Worker、1 次集成；返工专项单独记录，不替代正常基线。

## 已放行与剩余门槛

以下是 [052ebfe 批次](remote-acceptance.md) 的历史门槛，不能用于放行后续提交：

1. 远端 Git 固定提交拉取、Linux amd64 原生构建、SHA-256 校验和 `deploy/verify_node.py`。
2. 混合 CLI 真实模型 10/10 个独立样本。
3. 客户端断开恢复 120 秒 3/3、300 秒 3/3；无重复 Run、重复派工、回执漂移或契约降级。
4. GitHub 托管 CI：Ubuntu/macOS 离线检查、Go 漏洞扫描和 Secret pattern 检查全部通过。

仍待独立放行：

1. Orca 正式 Bot 身份和正式宿主窗口验收。
2. Studio 正式窗口、中文输入法、键盘导航、VoiceOver、减少动效、Developer ID 签名、公证和卸载验收；本机生命周期已通过后台实连，远端常驻和接管仍另验。
3. 维护者对 Draft PR 的人工审阅，以及是否合并公开 `main` 的独立决策。

不要求关闭 Mac，也不要求等待 24 小时。真实模型额度不足、候选 SHA 不一致、回执未知、远端契约漂移或授权范围变化时，停止对应批次，不换模型、不重发、不降级。

## 复验入口

```sh
make verify
make acceptance
make release-check RELEASE_DIR=/new/output
python3 -B integrations/test_model_chain.py bin/swarmctl
python3 -B integrations/live.py --execute --entry cli --bin /path/to/swarmctl --output /new/live
```

真实模型命令必须使用新的输出目录和自建 Demo。先核验成品 SHA、协议、模型策略和原检出状态，再执行入口验收。历史记录位于 `docs/archive/`，不作为当前放行证据。
