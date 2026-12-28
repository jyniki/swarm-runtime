# Runtime 4.0.0-alpha.1 · 验收证据摘要

这页按源码提交区分双机基线、公开合并和后续本地实测，不包含令牌、授权文件、原始模型请求正文或个人路径。原始 JSON、日志和交付补丁应保存在执行者的隔离证据目录中，并按下面的提交和摘要重新核对。

## PR #5 验收批次

[公开变更](https://github.com/jyniki/swarm-runtime/pull/5)以 `40a41d52a0a840574efa23fa22c41d1e21c6e53d` 为基线。下列证据分别绑定到执行检查的提交，不按分支名或 Alpha 版本号推断。

| 对象 | 证据 |
|---|---|
| [7a5487f](https://github.com/jyniki/swarm-runtime/commit/7a5487f126633f5fcc65d547adaa0e597101ed12) | Go 1.27.5，两端独立执行 `make release-check`。两个程序、两个平台归档、Demo 及两份 SBOM 的 SHA-256 逐项一致。`local-check.json` 按构建主机分别保留。 |
| macOS arm64 | 程序 `c5454ce29fdf607f28e947a61c39c312cf4961c91d6c5ee5e13c378e193d1a74`；本机 `SHA256SUMS` 摘要 `2cff53996211f4c6ff75ae7408745ba6384e7409244fea287adad9a45ab4a120`。 |
| Linux amd64 | 程序 `648dffaf8611217f7b54566e408ecf4dde62a003674574ace7cf282d06bc6ce8`；独立节点验证和[双机固定动作](remote-acceptance-pre-native.md)通过，保留首次策略预检超时记录。 |
| Studio `7ee904db6ae20b89470ac651c45a7a63013ea15b` + Runtime `7a5487f` | 0.10.0-alpha.5 Build 7，本地临时签名。身份、安装移动、卸载重装及 12 个实连场景通过。257 条事件重连未增加 Run 或尝试。 |
| [a810208](https://github.com/jyniki/swarm-runtime/commit/a8102085125831eea16a446b8b661734f216f461) | 仅修改三份工作流。[macOS、Ubuntu](https://github.com/jyniki/swarm-runtime/actions/runs/51393422724) 与[两项安全检查](https://github.com/jyniki/swarm-runtime/actions/runs/51393422656)通过。本机 `make release-check` 通过，7 项成品摘要与 `7a5487f` 一致；本批 Linux 仅交叉构建。 |
| Studio `e251be341c3e1dcd0b20a25ac2136ab505217aec` + Runtime `a810208` | 本机临时签名配对。41 项 Swift 测试、21 个回放场景和 12 个实连场景通过。离屏验证两版行意见定位、返回位置和重放去重，不代表前台辅助功能验收。 |

以上测试使用自建 Demo。Magpie `0.1.7236` 和 `0.1.7254` 的[隔离故障检查](model-chain.md#正式模型验收前的故障检查)各通过 3/7，未启动正式模型验收。以下历史批次单独计数。

## 双机验收基线

| 对象 | 值 |
|---|---|
| Runtime 成品源码 | `87a670bc1f4fc242417e247bcaf08aa034fda0ee` |
| PR #4 合入时的源提交 | `2fa5bfd594c899b129feb7d05fcbd7ec01322f49` |
| 公开合并提交 | `40a41d52a0a840574efa23fa22c41d1e21c6e53d` |
| 协议 | `swarm/4` |
| Runtime 版本 | `4.0.0-alpha.1` |
| Studio 配对提交 | `37c671f9f20edb32aa10eb7ae6134d6b30010f3e` |
| Studio 版本 | `0.10.0-alpha.5` Build 7 |
| Demo Git 基线 | `b314054cdf3f94d03d3d40bc888fa002c5665d2d` |

从成品源码到公开合并提交的差异只涉及文档与 CI。正式发布必须从新的 tag 重新生成并复验成品，不能把这份摘要当作发布清单。

## 自动与原生检查

- 本机 `make verify`：Go race、边界检查、静态检查、依赖校验通过。
- 本机 `make acceptance`、`make release-check`、SBOM、解包冒烟和协议负例通过。
- [GitHub PR #4](https://github.com/jyniki/swarm-runtime/pull/4)：源提交的 Ubuntu、macOS、Go 漏洞扫描、Secret pattern 四项检查通过。
- `rt_dev`：同一 Git 提交的 Linux amd64 原生构建、安装、节点核验和本地检查通过。[双平台复现参数与摘要](remote-acceptance-pre-native.md)包含 VCS 和链接器设置。
- Mac arm64 与 Linux amd64 的二进制、归档、Demo 包和 CycloneDX 清单按可信 `SHA256SUMS` 逐项核对。Mac 复验保留 Linux 原始清单摘要。

## 真实模型与入口

所有真实模型样本只使用自建 Demo，单个入口均为 1 Run、2 个并行 Worker、1 次集成，交付补丁独立重算 SHA-256，原检出保持干净。

| 入口 | 结果 | 身份边界 |
|---|---|---|
| CLI 混合 | 10/10 独立 Run | 本机 + `rt_dev` SSH/Git 节点 |
| Studio | 通过 | Studio 托管服务；停服、移动 App 后恢复同一实例，新增请求为 0 |
| T3 | 通过 | 隔离 ACP 宿主 |
| Multica | 通过 | 隔离 Profile、工作区和 Issue；未授权同名任务在派工前拒绝 |
| Orca | 通过 | 真实 MCP 与模型，但 Bot/聊天身份为模拟；不代表正式 Bot 验收 |

自动返工单独通过：首轮集成检查失败后，同一个 Run 进入第 2 版，重新规划、执行 2 个 Worker、集成和评审，最终交付只绑定第 2 版证据。

## 断线恢复

同一候选完成 6 个独立窗口：120 秒 3/3、300 秒 3/3。每个样本满足：

- 客户端断开期间仍完成计划、两个 Worker、集成和验证；
- 首次重连即返回 `ready`，Run、实例和交付哈希不变；
- 原操作键只核销一次，重复派工被抑制；
- 事件游标继续前进，原 Git 检出和临时服务清理通过。

这组测试只关闭测试 SSH 客户端，Mac 保持开机。它不证明真实断电、服务器故障或长期托管。

## 路由与档位

当时的生成模型和判档策略：

- Codex → `openai/gpt-6.3-astra`；
- Jcode → `deepseek/deepseek-flash`；
- 两端均使用 `jevgo/jev-latest`、`effort=auto`、`stays=turn`、`routing=order`。

证据分开记录请求档位、分类建议、实际发送档位、服务模型和供应商生效档位。本批网关没有提供可独立核实的生效档位，故该字段为 `unknown`；不能从出口档位推断真实计算量。

## 后续本地验收（独立计数）

Runtime `b2f8ddb49b6f006dbabd9726d4f3d2676620a7ce` 与 Studio `1f20aff8e5f84a6f0c8abcb9dcaa31b40f0e6772` 在 macOS arm64 上配对。Runtime 的 SHA-256 为 `0706520930f22a4c53b0ca73c98d2006e9d3af61c8650676997922d412d586bb`。

- `make release-check` 通过，八项摘要匹配。Linux 产物仅交叉编译。Orca MCP 使用模拟身份与合成上游，得到一次交付。
- Swift 桥连接包内 Runtime，回放 257 条事件，没有新增 Run 或 Attempt。真实模型 Go Demo 的两名 Worker 执行时间重叠；六次生成请求后交付。停服后恢复同一实例，五个尝试标识和补丁摘要不变，新增请求为零。
- 窗口交互、正式 Bot 和该提交的远端测试不包含在上述结果内。

## c1b8291 本地离线验收（独立计数）

Runtime 本地候选 `c1b8291` 在隔离工作树执行 `make acceptance` 通过。该批次只使用合成上游、临时 Git 仓库和回环服务，不调用真实模型、不访问真实项目，也不替代公开 PR 或正式发布门禁。

- macOS arm64 本机 Go race、边界、`go vet`、模块校验、安装和发布输入检查通过。`test_release_build.py` 用最小 Go 样例检查双目标重建与摘要拒绝，不能代替 Runtime 成品复验或 Linux 原生验收。
- 协议、实例、状态、授权、证据、预算、旧回执、错基线、双组路由和工具漂移均按拒绝路径验证，拒绝前没有业务写入或派工。
- Studio 本机设置、独立 ACP 会话恢复、Multica 回执测试、Orca MCP、故障注入、协调器交接、候选传递、三仓库交付和成本去重通过。未启动 T3 或 Multica 原生服务。
- 合成 1 Run / 2 Worker / 1 集成样本通过；丢回执、重启和重复请求均保持幂等，原始 Git 检出保持干净。

短时模拟断线与合成上游不证明真实 Magpie 或跨机持续交付。这批结果仅覆盖该提交的离线检查，不证明 GitHub 远端 CI、真实模型、正式 Bot、Developer ID、公证、Gatekeeper 或稳定版发布已经放行。

## 未完成门槛

- Orca 正式 Bot、正式宿主窗口和真实聊天会话；
- Studio 中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI；
- Developer ID、Apple 公证、Gatekeeper、卸载和全新安装；
- 远端常驻、跨机接管和真实断电；
- 正式发布审阅、版本 tag 和 GitHub Release。

这些门槛完成前，当前版本只能称为 Alpha 候选。

旧模型绑定示例已从公开文档移除；原始记录 SHA-256：`dfd5ba6811d440aa90fd9c2fc88c0fba38cb4f10abe248179fe773107ff1e90a`。
