# Changelog

本文件记录面向开源使用者的行为变化。内部验收日志和历史样本见 `docs/history` 或当前发布记录。

## Unreleased

- 补充公开仓库治理文件、白底架构图和执行流程图。
- 统一当前 `swarm/3` 发布状态说明。
- 将 Go module 迁移到 `github.com/jyniki/swarm-runtime`。**安装路径变更**：根包不再可安装，使用 `go install github.com/jyniki/swarm-runtime/cmd/swarmctl@latest`，命令名改为 `swarmctl`。

## 版本规则

- `0.x` 版本允许公开 API、配置和 CLI 发生破坏性变化，但必须在这里记录。
- `1.0.0` 之后，破坏性变化需要迁移说明或明确声明不支持迁移。
- Runtime 协议版本与产品版本独立。协议不匹配时拒绝连接，不自动迁移旧状态。
