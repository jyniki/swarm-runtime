# Swarm Runtime 3.0.0-alpha.1 当前发布记录

更新：2026-12-21｜当前提交：`f89b70a875326d51c4fda144a244611612ae7c7f`

这是当前 `swarm/3` 的权威状态记录。`docs/archive/acceptance-v2.md`、`docs/archive/evaluation.md` 和 `docs/archive/evidence.json` 中的历史样本仅用于历史追溯，不能作为当前版本的兼容性、远端版本或真实模型通过证据。

## 已通过

- `go test -race ./...`
- `go vet ./...`
- `go mod verify`
- `make acceptance`
- 干净提交 `make release-check`
- 全新实例、同版重启、事件分页、原操作回执和跨修订审查
- 真实模型正常交付和自动修复
- 真实受限侧问
- Orca、T3、Multica 和 Studio 的协议桥、授权隔离、幂等及故障回放

真实模型主线记录如下：

|场景|Run|结果|
|---|---|---|
|正常交付|`92f72bfe6ad596fd01320519`|1 规划、2 Worker、1 集成、1 评审，最终 `ready`|
|自动修复|`1ed7e7579edce8258873b2b7`|首次集成失败后重规划，4 Worker、2 集成、1 评审，最终 `ready`|
|受限侧问|`a4930c622a6f8f0194250c76`|回答 `当前任务已通过 verify 检查`，来源 `check:verify`，前后 Attempt 数不变|

当时的生成模型和判档策略：

```text
Codex → openai/gpt-6.3-astra
Jcode → deepseek/deepseek-flash
classifier=jevgo/jev-latest, effort=auto, stays=turn
```

请求档位、Jev 建议、网关发送、实际生效档位和服务模型分开记录。没有观测到的值保持 `unknown`，不由入口默认值推断。

## 版本边界

- 当前只支持 `swarm/3`。
- 旧协议、旧配置、旧 SQLite 状态和旧证据格式直接拒绝。
- 不迁移、不覆盖、不删除旧数据。
- 只有全新空目录和同版恢复属于当前支持范围。
- `rt_dev` 尚未完成当前 Runtime 3 的正式同版部署，因此不计入当前 alpha 发布通过证据。
- 本地当前候选已经完成发布级构建。正式公证、托管 CI 和远端同版部署仍是独立放行项。

## 当前后续门槛

1. 通过 Git 将当前提交交付到隔离的 `rt_dev` 构建环境，完成 Linux 原生构建和同版服务验收。
2. 用同一自建 Demo 验证远端断线恢复、服务重启、幂等回执和候选 Git 交付。
3. 完成 Studio 前台中文输入、VoiceOver、减少动效和键盘矩阵的原生专项证据。
4. 重新运行两个仓库的完整门禁并保持唯一干净 `main`。

任何上游额度不足、远端版本不匹配、回执状态不明或契约不匹配都会停止对应路径，不自动换模、不重发、不降级。

旧模型绑定示例已从公开文档移除；原始记录 SHA-256：`d2e8f94369629eace03348775d68f74e9cd0b57126b5fdd84df9302661fe3b8d`。
