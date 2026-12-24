# Swarm Runtime 4.0.0-alpha.1 · 当前发布记录

当前协议是 `swarm/4`。Runtime 与 Studio 独立构建、独立发版；当前实现只支持全新空目录安装和同版恢复。协议、配置、状态库、授权、证据或模型绑定不匹配时直接拒绝业务访问和派工，不迁移、不覆盖、不隐式降级。

## 当前可复核版本

| 项目 | 值 |
| --- | --- |
| Runtime 提交 | `d5ff99d69b9a874d3d62b7888f42dc44623eece8` |
| Runtime 版本 | `4.0.0-alpha.1` |
| Studio 配对提交 | `9136c35adfa3d215e760e8e3cb415344850ea949` |
| Studio 版本 | `0.10.0-alpha.6` Build 8 |
| 协议 | `swarm/4` |
| macOS arm64 Runtime SHA-256 | `a0d8ff2b1505e4781e82e37c2ba69daf0e000bbcbe405406da600d4ba86b16d6` |
| Linux amd64 Runtime SHA-256 | `d2136988f25de21ce212bd1257ff7912a4aca95b0d243892f90574daf0f41394` |

独立构建的 macOS 和 Linux 发行目录包含两个程序、两个归档、Demo、SBOM、`local-check.json` 和 `SHA256SUMS`。`rt_dev` 使用同一提交和 Go 1.27.5 原生构建，7 个分发文件与本机摘要一致。完整摘要保存在本次验收输出，不把本地重算值替代远端证据。

## 已通过的验收

- Runtime `make acceptance`：race、边界、安装卸载、原生路由、故障注入、契约、三方工作台模拟入口、远端连续性和发布内容通过。
- 原生路由固定绑定为 Codex → `group/swarm-controller` → `openai/gpt-6.3-astra`；Jcode → `group/swarm-worker` → `deepseek/deepseek-flash`；分类器为 `jev-latest`。每轮分类、请求档位、实际发送档位和服务模型分开记录。
- 本机稳定性门禁通过：正常 1 Run、2 Worker、1 集成、4 次分类、6 次生成；16 例分类故障回放和 2 例额度停止均通过。上游为回环合成服务，没有真实模型账号或真实额度。
- `rt_dev` 通过同版 Git 交付、错误来源/错误摘要拒绝、丢回执恢复、客户端断开后继续、Studio 恢复和清理验证。Studio 远端恢复为 1 Run、2 个合成 Worker、1 次集成、0 个模型请求。
- T3 ACP、Multica Profile、Studio Bridge 和 Orca MCP 各自独立跑通自建 Demo；每次 1 Run、2 Worker、1 集成，交付哈希相同。四项使用真实客户端协议和合成上游；Orca 身份是模拟宿主，不能当作正式 Bot 验收。
- Studio Build 8 支持本机 Codex、Pi、DSH、Jcode 配置发现、三端点输入、项目外 JSON、逐项密钥输入、可选本机钥匙串和原实例恢复补填。密钥不进入项目、端点文件或授权描述。

所有上述结果使用自建 Demo、回环服务、隔离 SSH 或离线夹具。它们证明协议、隔离、恢复和证据链行为，不证明模型质量、真实账号额度或正式签名。

## 尚未放行

1. 真实模型服务和真实额度下的 Runtime/Studio 端到端样本。
2. Orca 正式 Bot 身份、正式宿主窗口和真实聊天会话。
3. Studio 前台中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI。
4. Developer ID 签名、公证、Gatekeeper、全新安装和卸载。
5. 远端常驻服务、跨机接管和真实断电场景。本次断线仅关闭测试客户端，Mac 保持开机。
6. 正式 tag、GitHub Release 和外部贡献者从零安装复现。

在这些项目完成前，不能把当前 Alpha 描述为稳定正式版。

## 复验入口

```sh
make verify
make acceptance
make release-check RELEASE_DIR=/new/output
python3 -B integrations/stability_gate.py --series gateway \
  --candidate /path/to/release-output --output /new/gateway-report
python3 -B integrations/test_model_chain.py bin/swarmctl --t3
python3 -B integrations/test_model_chain.py bin/swarmctl --orca
```

每次验收必须使用新的输出目录、自建 Demo 和已核对的成品摘要。`preflight_only=true` 只算源码预检；交叉编译不能替代原生平台验证。真实模型命令另需单独授权和记录。
