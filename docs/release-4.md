# Swarm Runtime 4.0.0-alpha.1 · 开发候选

仅接受 `swarm/4`。本页区分实现、可复现测试和外部放行。历史真实模型 Run 归属 [v3 存档](archive/release-3.md)，不计入本版。

## v4 验证范围

|项目|证据边界|
|---|---|
|Runtime|`make acceptance` 使用自建仓库、隔离节点和合成上游；不证明真实模型可用或跨机交付。|
|Studio|`make verify` 检查 Swift 契约与故障回放；独立运行 `Packaging/integration.py --runtime … --bin …` 才验证本机服务连接。|
|发布|仅接受干净提交在新目录生成的 `make release-check` 报告。交叉编译不计作 Linux 原生运行。|
|待复验|真实双组出口、自动修复和受限侧问；四个正式宿主；同版双机与断线恢复；LayerFS、漏洞扫描、托管 CI、正式签名与公证。|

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
