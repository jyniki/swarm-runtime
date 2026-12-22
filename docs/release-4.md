# Swarm Runtime 4.0.0-alpha.1 · 当前开发候选

当前协议是 `swarm/4`。Runtime 与 Studio 独立构建、独立发版；当前候选只支持全新空目录安装和同版恢复。协议、配置、SQLite 状态、授权、证据或模型绑定不匹配时直接拒绝业务访问和派工，不迁移、不覆盖、不隐式降级。

## 当前候选

| 产品 | 当前审查对象 | 状态 |
|---|---|---|
| Runtime | `fix/acp-current` · `b4ca08f850753a6a5bb8f7869360739aa83adbb9` | 本机 `make release-check` 通过 |
| Studio | `fix/studio-current` · `1d716b7bd2e752708f8e330bce7da1e59571c5f4`，核心实现 `f72d1ca` | 本机 Swift、回放、实连和临时签名打包通过 |
| 公开仓库 | `jyniki/swarm-runtime:main` · `7365f97d271a9eac8e9e41111111056a8ff36191` | 当前候选尚未推送或创建 PR |

Runtime release-check 使用 Go 1.27.5 Darwin arm64，生成 macOS arm64、Linux amd64 交叉包、Demo 包、CycloneDX 清单和 SHA-256 校验文件。Linux 产物是交叉构建，不能作为 Linux 原生运行证据。

## 已验证边界

- `go test -race ./...`、完整 `make acceptance`、故障注入、目标预算、回执恢复、候选 Git 传递、MCP、Orca 桥、Multica 读写边界、SBOM 和解包冒烟通过。
- Magpie 固定路由：Codex → `group/swarm-controller` → `openai/gpt-6.3-astra`；Jcode → `group/swarm-worker` → `deepseek/deepseek-flash`。两组均使用 `jevgo/jev-latest`、`effort=auto`、`stays=turn`、`routing=order`。
- 模型响应必须有可验证终态和对应内容。HTTP 200、单独响应标识、空文本、空工具调用、截断、模型冲突或错误事件都不能放行；失败回合和未确认回合禁止自动重发。
- 工作台快照不暴露上游原始请求和响应标识。当前阻塞通过 `blocking_attempt` 绑定本修订、本代次和失败尝试；未知结果不反推原因。
- Studio 对 403 授权拒绝、503 结果未知、429 `budget_exhausted` 分别处理。授权撤销、只读降权或 Git 基线变化时不查询旧回执，不保留旧项目视图。
- 本机真实模型已经分别验证 CLI、临时 T3 ACP、Studio 原生桥、Orca 模拟聊天身份、Multica 隔离 Profile，以及自动返工专项。每个正常入口均为 1 Run、2 个并行 Worker、1 次集成；返工专项单独记录，不替代正常基线。

## 仍未放行

1. Runtime 当前提交尚未推送 GitHub，也未创建 Draft PR，因此没有托管 CI 结果。
2. `rt_dev` 尚未拉取当前候选，Linux 原生构建、服务安装、同版 Git 交付和远端恢复尚未计入本版证据。
3. 混合 CLI 10 个独立样本，以及客户端断开 120 秒、300 秒各 3 次，尚未在 `rt_dev` 运行。
4. Orca 正式 Bot 身份、Studio 正式窗口、中文输入法、键盘导航、VoiceOver、减少动效、Developer ID 签名、公证和卸载验收仍待独立放行。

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
