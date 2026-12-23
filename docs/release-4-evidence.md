# Runtime 4.0.0-alpha.1 · 验收证据摘要

这页是当前候选的版本化摘要，不包含令牌、授权文件、原始模型请求正文或个人路径。原始 JSON、日志和交付补丁应保存在执行者的隔离证据目录中，并按下面的提交和摘要重新核对。

## 身份

| 对象 | 值 |
|---|---|
| Runtime 成品源码 | `87a670bc1f4fc242417e247bcaf08aa034fda0ee` |
| Runtime PR 文档头 | `0849543527aa0b915427b51c198d5b42ec24baed` |
| 协议 | `swarm/4` |
| Runtime 版本 | `4.0.0-alpha.1` |
| Studio 配对提交 | `37c671f9f20edb32aa10eb7ae6134d6b30010f3e` |
| Studio 版本 | `0.10.0-alpha.5` Build 7 |
| Demo Git 基线 | `b314054cdf3f94d03d3d40bc888fa002c5665d2d` |

PR 文档头只更新说明和放行边界，不改变已构建 Runtime 二进制。正式发布必须从新的 tag 重新生成并复验成品，不能把这份摘要当作发布清单。

## 自动与原生检查

- 本机 `make verify`：Go race、边界检查、静态检查、依赖校验通过。
- 本机 `make acceptance`、`make release-check`、SBOM、解包冒烟和协议负例通过。
- GitHub PR #4：Ubuntu 离线检查、macOS 离线检查、Go 漏洞扫描、Secret pattern 检查共 6 项通过。
- `rt_dev`：同一 Git 提交的 Linux amd64 原生构建、安装、节点核验和本地检查通过。发布构建使用 `-buildvcs=false -trimpath`，避免 Git 检出构建写入与归档不同的 VCS 元数据。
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

当前固定绑定：

- Codex → `group/swarm-controller` → `openai/gpt-6.3-astra`；
- Jcode → `group/swarm-worker` → `deepseek/deepseek-flash`；
- 两组均使用 `jevgo/jev-latest`、`effort=auto`、`stays=turn`、`routing=order`。

证据分开记录请求档位、分类建议、实际发送档位、服务模型和供应商生效档位。本批网关没有提供可独立核实的生效档位，故该字段为 `unknown`；不能从出口档位推断真实计算量。

## 未完成门槛

- Orca 正式 Bot、正式宿主窗口和真实聊天会话；
- Studio 中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI；
- Developer ID、Apple 公证、Gatekeeper、卸载和全新安装；
- 远端常驻、跨机接管和真实断电；
- Draft PR 人工审阅、合并 `main`、正式 tag 和 GitHub Release。

这些门槛完成前，当前版本只能称为 Alpha 候选。
