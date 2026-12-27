# Swarm Runtime 4.0.0-alpha.5 · 开发候选

当前源码使用 `swarm/4`、`native/3` 和 `swarm/task-v1`。Runtime 可独立使用；Studio 是单独构建的客户端。[验收记录](release-evidence.md)只适用于列明的提交和程序摘要。本批是开发验收，尚未创建正式 tag 或发布安装包。

## 安装与验证边界

- 只在空目录初始化。状态库安装头为 `swarm/4:native/3:4.0.0-alpha.5`，不接受其他版本或未绑定发行版本的安装头。协议、配置、状态或证据不匹配时停止业务访问和派工；不会迁移或覆写已有数据。
- [双模型配置](model-chain.md)仅包含两个端点与两个模型名。运行时按[任务结构](internal-routing.md)决定推理强度，不调用分类服务。`agent-status`、`route-check` 和 `doctor` 是诊断命令，不能证明上游可推理或账号有余额。
- 发布检查以同一干净提交的 `SHA256SUMS` 和原生平台复验记录为准。配对包另核对 `pair.json` 中的两端提交与程序摘要。旧版的 CI、包签名和配对记录均不作为本版证据。
- 当前候选对可恢复失败持续返工，重复缺口与检查数不变不会自动阻塞。显式执行上限、模型额度、权限和未知结果核销仍有效。旧实例仅用于原版本，不导入新目录。
- [已验配对](release-evidence.md)：Runtime `dc355b3` 与 Studio Build 96。两平台各自原生构建；[双节点、断线和移交](remote-acceptance.md)使用固定动作或回环响应，不代表真实供应商、正式常驻或后续提交通过。
- [单通道测试](model-chain.md)无需创建实例。前批 `602b9f5` 的 Swift 核心与配套程序已使用真实 DeepSeek Worker 完成一次生成；总控未配置，未发起双模型任务。CLI 和四个工作台的交付样本使用回环模拟模型。

## 尚未放行

1. 供应商来源可独立核实且生效推理强度可观察的 Runtime/Studio 端到端样本。回环声明不能证明真实供应商或内部执行。
2. Orca 正式 Bot 身份、正式宿主窗口和真实聊天会话。
3. Studio 前台中文输入法、键盘导航、VoiceOver、减少动效、窄窗口和高 DPI。
4. Studio 的 Developer ID 签名、公证、Gatekeeper 和正式包安装、卸载。Runtime 平台包的隔离安装检查单独记录。
5. 远端真实模型长任务、常驻服务持续运行和故障接管。
6. 正式 tag、GitHub Release 和外部贡献者从零安装复现。

在这些项目完成前，不能把当前 Alpha 描述为稳定正式版。

## 复验入口

```sh
make acceptance
make release-check RELEASE_DIR=/new/output
python3 -B integrations/stability_gate.py --series gateway \
  --candidate /path/to/release-output --output /new/gateway-report
python3 -B integrations/test_model_chain.py bin/swarmctl --t3
python3 -B integrations/test_model_chain.py bin/swarmctl --orca
```

每次验收必须使用新的输出目录、自建 Demo 和已核对的成品摘要。`preflight_only=true` 只算源码预检；交叉编译不能替代原生平台验证。真实模型命令另需单独授权和记录。
