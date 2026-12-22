# Swarm Runtime 4.0.0-alpha.1 · 开发候选

仅接受 `swarm/4`。本页区分实现、可复现测试和外部放行。历史真实模型 Run 归属 [v3 存档](archive/release-3.md)，不计入本版。

## v4 验证范围

|项目|证据边界|
|---|---|
|Runtime|`make acceptance` 使用自建仓库、隔离节点和合成上游；不证明真实模型可用或跨机交付。|
|Studio|`make verify` 检查 Swift 契约与故障回放；独立运行 `Packaging/integration.py --runtime … --bin …` 才验证本机服务连接。|
|发布|仅接受干净提交在新目录生成的 `make release-check` 报告。交叉编译不计作 Linux 原生运行。|
|待复验|正式宿主与前台交互；同版双机、混合 CLI 和断线恢复；托管 CI、正式签名与公证。|

## 本机实测 · 2026-12-22

Runtime 源码 `46d2ced7cd656ec4e3703b5f74a4cfaf8f641ea9`，Darwin arm64 二进制 SHA-256 `16f54282ca55550779c02375f97cac93f1ac57ccefe87cd4c925d5ae8c37f237`，Studio 原生桥 `fea61bf`。仅自建 Git Demo，按样本分别核对 `swarm/4` 证据、交付摘要、原检出、并发、双组实际出口及复验结果。下表计数依次是 Run、成功 Worker、集成；均使用真实上游，宿主范围单独列明。

|入口或专项|计数|判定与限制|
|---|---|---|
|CLI|1/2/1|通过；不依赖工作台。|
|Studio|1/2/1|原生桥通过；受限侧问引用 `check:verify`，原尝试未变。未验正式窗口。|
|T3 Code|1/2/1|临时本机宿主 ACP 通过。|
|Orca 首测|1/2/1|模拟聊天身份。后端交付成功，但规划耗时约 49 秒，外层 35 秒超时，客户端失败。|
|Orca 独立复测|1/2/1|MCP 验证脚本改为限时只查原 Run；新样本通过，三次回查零重派。模拟身份不证明正式 Bot 身份绑定。|
|Multica|1/2/1|临时服务、数据库及隔离 Profile 通过；同标题未授权任务被拒，重复触发仅一份回执。|
|CLI 返工|1/4/2|独立注入首次集成失败，重规划后修订 2 通过；不计入正常样本。|

正常路径每样本 6 次生成，返工 11 次。两个模型出口可核实，发送强度有记录；Jev 分类建议与供应商实际生效强度均未观测，不能从发送值推断。

本地 `make acceptance`、干净构建 `make release-check`、八项摘要及 `govulncheck` 通过。macOS 原生解包运行，Linux amd64 仅交叉构建。另验 LayerFS 投影与共享、本机写入路径与决策解析短时 fuzz。Studio 通过 27 项 Swift 测试、14 种回环场景、服务实连与临时签名打包。上述证据均不能替代托管 CI、Linux 原生运行或正式签名公证。

固定路由为：

```text
Codex     → group/swarm-controller → openai/gpt-6.3-astra
Jcode     → group/swarm-worker    → deepseek/deepseek-flash
classifier=jevgo/jev-latest, effort=auto, stays=turn
```

请求档位、Jev 建议、网关发送、实际生效档位和服务模型分开记录。没有观测到的值保持 `unknown`，不由入口默认值推断。

## 版本边界

- 当前只支持 `swarm/4`。
- 旧协议、旧配置、旧 SQLite 状态和旧证据格式直接拒绝。
- 不迁移、不覆盖、不删除旧数据。
- 只有全新空目录和同版恢复属于当前支持范围。
- `rt_dev` 尚未完成当前 Runtime 4 的正式同版部署，因此不计入当前 alpha 发布通过证据。
- 正式公证、托管 CI 和远端同版部署仍是独立放行项。

## 当前后续门槛

1. 通过 Git 将当前提交交付到隔离的 `rt_dev` 构建环境，完成 Linux 原生构建和同版服务验收。
2. 用同一自建 Demo 验证远端断线恢复、服务重启、幂等回执和候选 Git 交付。
3. 完成 Studio 前台中文输入、VoiceOver、减少动效和键盘矩阵的原生专项证据。
4. 重新运行两个仓库的完整门禁并保持唯一干净 `main`。

任何上游额度不足、远端版本不匹配、回执状态不明或契约不匹配都会停止对应路径，不自动换模、不重发、不降级。
