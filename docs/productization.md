# 产品化路线与放行门槛

Runtime 和 Studio 独立发版。Runtime 当前是 `4.0.0-alpha.8`，只接受 `swarm/6`；Studio 只连接当前协议、当前实例和明确授权。Studio 版本由独立仓库的 `Packaging/Info.plist` 定义，配对时按成品核对 `pair.json`。旧协议、旧状态库和旧配置不迁移、不覆盖、不隐式降级。

## 当前状态

两个产品均处于 Alpha。按[历史验收批次](release-evidence.md)核对源码、平台、成品摘要和配对版本；[发布记录](release-6.md)列出各批次的适用范围。检查当前变更时，以待审提交自己的 CI 和实测记录为准。[本地故障验收](model-chain.md#正式模型验收前的故障检查)不替代真实模型交付。

### 当前能力与历史验证范围

- Runtime Engine、生命周期、存储、执行分派、工作区和 LayerFS 已拆分。
- Goal、自主执行、回执、事件、侧问、跨修订审查和 Git Worktree 交付已接入。
- CLI、HTTP/SSE、ACP、MCP 和 Multica Profile 共享同一 Runtime 状态。
- 为两个 Agent 分别配置 Provider 与 Model，本地策略按任务判档，内置 ModelKit 按模型前缀映射。请求、出口、正文声明、推理用量和生效回执分开记录。
- 失败、响应中断、回执未知和评审拒绝进入持续返工或核销流程，不自动静默重发。未设置执行上限时，重复缺口和无进展不自动停止返工。
- 前版的本机、远端 Linux 原生、混合 CLI、断线恢复、Studio 托管服务、T3、Multica 和 Orca MCP 隔离 Demo 已有独立验收记录。
- 设计原型仅在归档中保留；[验收证据](release-evidence.md)按提交标注范围，旧样本不参与新版本放行。

## 产品阶段

### Alpha：可安装和可诊断（当前）

- 提供 macOS arm64、Linux amd64 包和校验文件。
- 空目录安装、`swarmctl init`、`project add`、`doctor`、Demo 和证据导出独立完成。
- 连接失败、协议不匹配、实例不匹配、授权不足、项目身份变化、过期操作、未知回执和额度停止有稳定错误码。
- CI 只接受干净提交。手动[预演双平台包](release.md#github-双平台预演和发布)只验证，推送匹配的版本 tag 才发布。

### Beta：稳定运行和恢复

- 验证正式远端常驻、跨机接管和崩溃恢复。断开测试客户端与隧道模拟 Mac 离线，单列测试边界，不要求关闭用户设备。
- 完成 Studio 真实前台窗口、中文输入、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI 验收。
- 完成 Orca 正式 Bot 宿主验收；T3、Multica、Studio 的当前候选支持矩阵继续保持独立证据。
- 完成 Studio 的连接文件选择、远端隧道重建、服务撤权后的重连和卸载体验。

### Release Candidate：安全和发布

- 完成 Developer ID 签名、公证、Gatekeeper、全新安装、卸载和回滚边界检查。
- 完成协议解析、路径边界 fuzz、SBOM、威胁模型、配置参考、API Schema、错误码和故障恢复手册复核。
- 发布 `4.0.0-rc.1` Runtime 和独立 Studio RC；每份证据绑定提交、契约版本、平台和成品摘要。
- 完成正式 tag、托管制品、校验文件和 GitHub Release 的复核。

### Stable：正式产品

Runtime `4.0.0` 与 Studio `1.0.0` 分别发布。稳定版本只承诺当前协议、当前状态格式、当前配置格式和文档列出的平台；产品不会为了兼容旧状态而自动迁移或覆盖用户数据。

## 后续执行顺序

1. CLI 和四个工作台的直连样本见[前版验收记录](release-6.md#本机直连验收)。在同版 Linux 原生构建通过后，核对两端授权与未确认回执，用自建 Demo 分别复验混合 Git 交付与断线恢复。
2. 完成 Orca 正式 Bot、Studio 前台质量和远端常驻/接管专项，分别保留当前提交的独立报告。
3. 完成 Developer ID、公证、Gatekeeper、卸载和全新安装，冻结 Alpha API 后生成 RC。
4. 在全新目录和同版恢复上运行最终发布门禁，核对同一制品 ID、CycloneDX、SHA256SUMS、Demo 和文档。
5. 通过 RC 审阅后分别发布 Runtime 和 Studio 稳定版，不维护旧版兼容层。
