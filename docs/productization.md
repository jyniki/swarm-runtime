# 产品化路线与放行门槛

Runtime 和 Studio 独立发版。Runtime 当前进入 `4.0.0-alpha.1`，只接受 `swarm/4`；Studio 只连接当前协议和当前实例。旧协议、旧状态库和旧配置不迁移、不覆盖、不隐式降级。

本地候选按[发布记录](release-4.md)中的成品摘要和实际提交核对。本批新增本机 Studio 生命周期协议、macOS 路径别名绑定修复、恢复中心停止/恢复操作和恢复失败进程清理。候选仍在独立分支，未推送、未合入公开 `main`；旧 `052ebfe` 远端记录只能作为历史证据，不能替代当前候选复验。

## 当前已完成

- Runtime Engine、生命周期、存储、执行分派、工作区和 LayerFS 已拆分。
- Goal、自主执行、回执、事件、侧问、跨修订审查和 Git Worktree 交付已接入。
- CLI、HTTP/SSE、ACP、MCP 和 Multica Profile 共享同一 Runtime 状态。
- 当前开发树的 `doctor` 与 `route-check` 区分本地配置拒绝、执行工具不足和 Magpie 双组预检失败；HTTP 握手区分协议、实例与授权错误。[连接排查](operations.md#连接排查)与[错误码](error-codes.md)说明客户端如何处理。当前候选还通过本机 `make acceptance` 与 Studio 生命周期实连；`rt_dev` 旧记录不覆盖本批新增改动。
- 本版各项结果以[当前记录](release-4.md)及对应构建报告为准。
- 旧版验收记录和旧 HTML 原型移到 `docs/archive/`，不再作为当前产品入口。
- 历史 `052ebfe` 在 `rt_dev` 已完成 Git 固定提交、Linux amd64 原生构建和隔离安装；混合 CLI 10/10、120 秒断线 3/3、300 秒断线 3/3 全部通过。

## 产品化阶段

### Alpha：可安装和可诊断

- 提供 macOS arm64、Linux amd64 包和校验文件。
- 空目录安装、`swarmctl init`、`project add`、`doctor`、Demo 和证据导出必须独立完成。
- 连接失败、协议不匹配、实例不匹配、授权不足、项目身份变化、过期操作、未知回执和额度停止必须有稳定错误码。
- CI 只接受干净提交，发布 workflow 只从版本 tag 构建。

### Beta：稳定运行和恢复

- 完成 Runtime Linux 原生同版部署、常驻服务、崩溃恢复、断线续跑和远端回执核销。
- 完成 Studio 首次连接、项目身份确认、多实例切换、收件箱、Decision Inbox、恢复中心和交付报告。
- 完成中文输入、键盘导航、VoiceOver、减少动效、窄窗口和真实前台窗口验收。
- Orca、T3、Multica、Studio 分别完成 1 Run、2 Worker、1 集成的独立验收。

### Release Candidate：安全和发布

- 完成威胁模型、协议解析与路径边界 fuzz、SBOM、签名、公证和卸载验证。
- 完成当前协议兼容矩阵、配置参考、API Schema、错误码文档和故障恢复手册。
- 真实模型、合成模型、远端节点和模拟回放分开记录，不能互相替代。
- 发布 `4.0.0-rc.1` Runtime 和独立 Studio RC，所有证据绑定提交、契约版本和环境摘要。

### Stable：正式产品

Runtime `4.0.0` 与 Studio `1.0.0` 分别发布。稳定版本只承诺当前协议、当前状态格式、当前配置格式和文档中列出的平台；产品不会为了兼容旧状态而自动迁移或覆盖用户数据。

## 立即执行顺序

1. `integrations/test_contract.py` 已覆盖 CLI 诊断、握手和交付拒绝。下一步在新提交上复核 Linux 与 macOS 的托管 CI 结果，单独记录远端实测。
2. 将旧版脚本和旧 HTML 继续清理到 `docs/archive/` 或删除，所有当前文档只指向 `release-4.md` 和当前路线图。
3. 发布流程已加入[同一批成品的原生复验](release.md#复验同一批成品)。正式发布前须核对两个平台的托管日志、同一制品 ID、CycloneDX 清单、成品摘要与 Demo 证据。静态检查和本机复验不能替代托管作业。
4. 完成 Studio 的前台窗口、中文输入、辅助功能、签名、公证和卸载验收。
5. 完成 Orca 正式 Bot、T3、Multica 与 Studio 四个入口的独立原生支持矩阵；每端各自保留 1 Run、2 Worker、1 集成证据。
6. 在 Draft PR 经过人工审阅后，再单独决定是否合入 Runtime `main`；Studio 继续独立发布。
7. 以全新空目录和同版恢复为发布门槛，生成 `4.0.0-rc.1`，随后再进行正式版发布审核。
