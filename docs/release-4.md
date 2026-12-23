# Swarm Runtime 4.0.0-alpha.1 · 当前候选

当前协议是 `swarm/4`。Runtime 与 Studio 独立构建、独立发版；当前候选只支持全新空目录安装和同版恢复。协议、配置、SQLite 状态、授权、证据或模型绑定不匹配时直接拒绝业务访问和派工，不迁移、不覆盖、不隐式降级。

## 当前候选身份

| 产品 | 提交 | 状态 |
|---|---|---|
| Runtime | `87a670bc1f4fc242417e247bcaf08aa034fda0ee` | `4.0.0-alpha.1`，GitHub Draft PR #4，6 项托管检查通过 |
| Studio | `37c671f9f20edb32aa10eb7ae6134d6b30010f3e` | `0.10.0-alpha.5` Build 7，本机配对包，ad hoc 签名 |
| Demo | `b314054cdf3f94d03d3d40bc888fa002c5665d2d` | 独立 Go Git 仓库，仅用于本轮验收 |

Runtime 成品身份以对应的 `local-check.json`、`SHA256SUMS`、构建主机和 Git 提交共同确定。当前 PR 头部的 `0849543` 只更新文档；可执行成品仍绑定 `87a670b`。详见[版本化证据摘要](release-4-evidence.md)。Studio 的 `SwarmRuntimeSHA256` 与同批 macOS Runtime 成品一致。当前 Studio 配对包只在本机输出目录保存，未公开或发布。

## 当前批次已验证

- Runtime 本机 `make acceptance`、竞态检查、故障注入、协议负例、SBOM、归档冒烟和 `make release-check` 通过。
- GitHub PR #4 的 Ubuntu、macOS、Go 漏洞扫描和 Secret pattern 检查共 6 项全部成功，PR 仍为 Draft，未合并 `main`。
- `rt_dev` 直接从 Git 拉取同一提交，Linux amd64 原生构建、安装、节点核验和本地检查通过。构建使用 `-buildvcs=false -trimpath` 对齐发布归档，避免 Git 检出构建写入不同 VCS 元数据。
- Mac arm64 与 Linux amd64 的二进制、平台归档、Demo 包和 CycloneDX 清单逐项按原始清单核对。Linux 清单在 Mac 复验时保持原值，没有用本机重新生成的摘要替代它。
- 同一候选完成混合真实模型 CLI 10/10 个独立 Run；每个 Run 为 2 个并行 Worker、1 次集成和 1 个远端回执。
- 客户端断开 120 秒 3/3、300 秒 3/3 通过。6 个样本均在首次重连前完成交付，Run、实例、事件游标和交付哈希保持一致，重复派工被抑制。
- Studio 配对前会在 macOS 原生复验 Runtime，拒绝错误清单、错误提交、软链接和重封装程序。Studio 后台真实模型检查验证了 2 Worker 并行、服务停止、App 移动后同实例恢复和零新增派工。
- Studio、T3、Multica、Orca 四个入口各有一份独立真实模型 Demo：1 Run、2 Worker、1 集成、干净原检出和可复核交付补丁。Orca 本轮使用模拟聊天/Bot 身份，不能替代正式 Bot 宿主验收。
- 自动返工单独通过：首轮集成检查失败后，同一个 Run 创建第 2 版，重新规划并完成 2 Worker、集成和评审；失败现场没有混入正常成功率。

当前批次的完整逐样本审计保留在本机 `outputs/rt-dev-87a670b-gate/验收报告.md` 和 `verified-results.json`，不作为仓库运行时输入，也不替代托管发布制品。历史批次只用于追溯，不能抵扣当前候选的门槛。

## 模型与路由证据

当前固定绑定为 Codex → `group/swarm-controller` → `openai/gpt-6.3-astra`，Jcode → `group/swarm-worker` → `deepseek/deepseek-flash`。两组均使用 `jevgo/jev-latest`、`effort=auto`、`stays=turn`、`routing=order`。

证据分别记录请求档位、分类建议、实际发送档位、服务模型和供应商生效档位。本批真实网关没有提供可独立核实的生效档位，因此该字段保留 `unknown`；不能从 `high`、`medium` 或 `low` 的出口档位倒推实际计算量。

## 仍需独立放行

1. Orca 正式 Bot 身份、正式宿主窗口和真实聊天会话验收。
2. Studio 真实前台窗口的中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI 验收。
3. Studio Developer ID 签名、公证、Gatekeeper、卸载和全新安装验证。
4. 远端常驻服务、跨机接管和真实断电场景；本轮断线测试只关闭了测试 SSH 客户端，Mac 保持开机。
5. 维护者对 Draft PR 的人工审阅，以及是否合并公开 `main` 的独立决定。
6. 正式 tag、托管发布制品和 GitHub Release。当前没有推送 tag，也没有发布 Release。

上述项目不影响当前 Alpha 候选的本地验收结论，但在完成前不能宣称 Runtime/Studio 已是稳定正式版。

## 复验入口

```sh
make verify
make acceptance
make release-check RELEASE_DIR=/new/output
python3 -B integrations/test_model_chain.py bin/swarmctl
python3 -B integrations/live.py --execute --entry cli --bin /path/to/swarmctl --output /new/live
```

真实模型命令必须使用新的输出目录和自建 Demo。先核验成品 SHA、协议、模型策略和原检出状态，再执行入口验收。`preflight_only=true` 只算预检；交叉编译不能作为原生平台验证。
