# Swarm Runtime 4.0.0-alpha.1 · 当前发布记录

## 最新未发布的本机候选

Runtime `fa4254275183e795ed957b2ab9efdc2bec0945c7` 与 Studio `4b9fd53c8b2987fd8ab9dd3c8ad8295145a79ee7` 已独立构建，Runtime `make release-check`、Studio `make verify`、`make package`、配对身份和合成集成通过。Runtime GitHub CI 的 Ubuntu、macOS、漏洞和秘密模式检查通过。Runtime PR #17 仍为 OPEN；以下本机 ad hoc 包不是 GitHub Release、没有公证：ZIP SHA-256 `dc75a02ce422cd5b4086eb64150aaa7f971fdd8dd3b7c477155975230b3058f6`。

本机目录回环验收覆盖 401、403、429、目录不支持、损坏/超大结果、重定向、超时、不同密钥、绑定/启动/授权漂移及零派工。257 条 SSE 重连未新增 Run 或 Attempt。只验证合成目录服务和真实 Runtime/Studio 进程，不宣称真实服务商支持目录、真实模型推理或真实模型交付。配对身份详见 Studio 构建记录与 `pair.json`；Linux amd64 仍仅交叉编译。

当前协议是 `swarm/4`。Runtime 与 Studio 独立构建、独立发版；当前实现只支持全新空目录安装和同版恢复。协议、配置、状态库、授权、证据或模型绑定不匹配时直接拒绝业务访问和派工，不迁移、不覆盖、不隐式降级。

## 本机配对候选

下表标识已验证的成品。源码分支上的后续文档提交不改变这批成品的身份。版本号相同不代表程序摘要相同。

| 项目 | 值 |
| --- | --- |
| Runtime 提交 | `0e1de22e0fbaaf8d95eded9ee07290745de1aecf` |
| Studio 配对提交 | `6ee4512bf1b37a9f43c687000d4cebfb1fc001a6` |
| Studio 版本 | `0.10.0-alpha.6` Build 8，本机 ad hoc 签名 |
| macOS arm64 程序 SHA-256 | `c74e2148a726bfccdff101a9d053b0b9aaaef2757111e028d81c2f1caf1525bc` |
| Linux amd64 程序 SHA-256 | `fd346e880aebff5a1ef2f4d458208cc7b12294d25e0c22dfd363630d1fe78b6a`（仅交叉编译） |

- macOS arm64：`make acceptance` 与 `make release-check` 通过。原生安装、卸载、重装、同版恢复、解压后的 CLI 和 Demo 均在隔离环境验证。
- 配对检查核对两个源码提交、内置程序摘要及许可。用包内 `swarmctl` 执行 `integrations/test_native_routes.py`：总控与 Worker 各覆盖额度耗尽、限流和原因不明三种分类器 429。每例只有一次分类请求，没有生成请求，`inspect` 和 `evidence` 记录一致。
- `agent-status`、`route-check` 和 `doctor` 分别用于本机 CLI 状态、服务配置和运行环境检查。它们不能证明账号额度或真实推理可用性。参见[模型链路](model-chain.md)。

## 已有专项样本的适用范围

[远端验收](remote-acceptance.md)对应 Runtime `d5ff99d`，不是上表候选的 Linux 原生验收。该样本包含双节点 Git 交付、丢回执恢复、客户端断开后继续执行和 Studio 恢复。客户端断开时 Mac 保持开机。

同批 T3 ACP、Multica Profile、Studio Bridge 和 Orca MCP 各自使用自建 Demo 和合成上游，分别完成 1 个 Run、2 个 Worker、1 次集成。Orca 使用模拟身份。四端独立验收，不要求串行使用。

## 尚未放行

1. 真实模型服务和真实额度下的 Runtime/Studio 端到端样本。
2. Orca 正式 Bot 身份、正式宿主窗口和真实聊天会话。
3. Studio 前台中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI。
4. Developer ID 签名、公证、Gatekeeper、全新安装和卸载。
5. 上表提交的 Linux 原生构建、跨机 Git 交付与常驻接管。客户端离线演练只断开测试连接。
6. 正式 tag、GitHub Release 和外部贡献者从零安装复现。

在这些项目完成前，不能把当前 Alpha 描述为稳定正式版。

## 复验入口

```sh
make verify
make acceptance
make build
python3 -B integrations/test_native_routes.py bin/swarmctl
make release-check RELEASE_DIR=/new/output
python3 -B integrations/stability_gate.py --series gateway \
  --candidate /path/to/release-output --output /new/gateway-report
python3 -B integrations/test_model_chain.py bin/swarmctl --t3
python3 -B integrations/test_model_chain.py bin/swarmctl --orca
```

每次验收必须使用新的输出目录、自建 Demo 和已核对的成品摘要。`preflight_only=true` 只算源码预检；交叉编译不能替代原生平台验证。真实模型命令另需单独授权和记录。
