# Swarm Runtime 4.0.0-alpha.1 · 当前候选

当前协议是 `swarm/4`。Runtime 与 Studio 独立构建、独立发版；当前候选只支持全新空目录安装和同版恢复。协议、配置、SQLite 状态、授权、证据或模型绑定不匹配时直接拒绝业务访问和派工，不迁移、不覆盖、不隐式降级。

## PR #5 验收范围

[PR #5](https://github.com/jyniki/swarm-runtime/pull/5) 分两批核对：`7a5487f` 验证 macOS 与 Linux 独立构建、跨机 Git 交付及 Studio 配对；`a810208` 仅修改工作流，四项托管检查通过。详见[各批次证据](release-evidence.md)。这些检查未覆盖正式 Orca Bot、真实模型或发布签名。

## 历史批次与验证范围

历史数据用于复现，不代表其他提交已经通过同一验收。合入源码与发布版本是两个不同步骤。

| 批次 | 验证范围 |
|---|---|
| Runtime `87a670b` + Studio `37c671f` | 下文的双机、断线、四入口和真实模型样本。Demo 基线 `b314054`。 |
| Runtime `40a41d5` | macOS arm64 与 Linux amd64 独立原生重建。两端程序分别与上述成品逐字节一致，均通过回环冒烟。没有重复计入真实模型样本。 |
| Runtime `b2f8ddb` + Studio `1f20aff` | 后续本地候选，增加 Orca 状态诊断与远端重启验收脚本。macOS 发布检查、Studio 实连和真实模型 Demo 通过。Linux 仅交叉编译，Orca 使用模拟身份。 |

同一版本字符串不能区分这些成品。按 [验收证据摘要](release-evidence.md) 核对提交、构建主机、`local-check.json` 和 `SHA256SUMS`。Studio 另核对 `pair.json` 和内置程序摘要。配对包仅供本机使用，采用 ad hoc 签名。

## 历史双机与真实模型基线（`87a670b`）

- Runtime 本机 `make acceptance`、竞态检查、故障注入、协议负例、SBOM、归档冒烟和 `make release-check` 通过。
- Linux 节点直接从 Git 拉取同一提交，原生构建、安装和节点核验通过。复现方法见[远端同版验收](remote-acceptance-pre-native.md)。
- Mac arm64 与 Linux amd64 的二进制、平台归档、Demo 包和 CycloneDX 清单逐项按原始清单核对。Linux 清单在 Mac 复验时保持原值，没有用本机重新生成的摘要替代它。
- 同一候选完成混合真实模型 CLI 10/10 个独立 Run；每个 Run 为 2 个并行 Worker、1 次集成和 1 个远端回执。
- 客户端断开 120 秒 3/3、300 秒 3/3 通过。6 个样本均在首次重连前完成交付，Run、实例、事件游标和交付哈希保持一致，重复派工被抑制。
- Studio 配对前会在 macOS 原生复验 Runtime，拒绝错误清单、错误提交、软链接和重封装程序。Studio 后台真实模型检查验证了 2 Worker 并行、服务停止、App 移动后同实例恢复和零新增派工。
- Studio、T3、Multica、Orca 四个入口各有一份独立真实模型 Demo：1 Run、2 Worker、1 集成、干净原检出和可复核交付补丁。Orca 本轮使用模拟聊天/Bot 身份，不能替代正式 Bot 宿主验收。
- 自动返工单独通过：首轮集成检查失败后，同一个 Run 创建第 2 版，重新规划并完成 2 Worker、集成和评审；失败现场没有混入正常成功率。

逐样本审计记录保留在隔离验收目录中。重新构建、恢复测试和真实模型样本分别计数；后续候选不能沿用其他程序摘要的放行结论。

## 模型与路由证据

当时的生成模型为 Codex → `openai/gpt-6.3-astra`，Jcode → `deepseek/deepseek-flash`。两端均使用 `jevgo/jev-latest`、`effort=auto`、`stays=turn`、`routing=order`。

证据分别记录请求档位、分类建议、实际发送档位、服务模型和供应商生效档位。本批真实网关没有提供可独立核实的生效档位，因此该字段保留 `unknown`；不能从 `high`、`medium` 或 `low` 的出口档位倒推实际计算量。

## 仍需独立放行

1. Orca 正式 Bot 身份、正式宿主窗口和真实聊天会话验收。
2. Studio 真实前台窗口的中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI 验收。
3. Studio Developer ID 签名、公证、Gatekeeper、卸载和全新安装验证。
4. 远端常驻服务、跨机接管和真实断电场景；本轮断线测试只关闭了测试 SSH 客户端，Mac 保持开机。
5. 对实际发布提交进行独立审阅，核对正式 tag、托管制品和 GitHub Release。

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

区间 Demo 的两个函数都接受元组和双元素列表混合输入。`normalize([[1,2]])` 必须得到 `[(1,2)]`，即使不发生合并也要返回元组；`serialize([[5,7],(-1,2)])` 必须按原顺序得到 `5:7,-1:2`。复查样本时要对照当次的 `verify.py`。集成检查通过但最终评审拒绝的 Run 仍算失败，不能用重跑覆盖。

旧模型绑定示例已从公开文档移除；原始记录 SHA-256：`d56bcd24e7774a0e799d5cfe97f13d9d59a80c1a4ea7c126b509600f9f935c11`。
