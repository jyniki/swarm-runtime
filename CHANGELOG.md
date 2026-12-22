# Changelog

本文件记录面向开源使用者的行为变化。内部验收日志和历史样本见 `docs/archive` 或当前发布记录。

## Unreleased

- 总控规划和返工均收到 `max_tasks` 硬上限，包含只读任务。空计划与超限计划分别诊断，均不截断、不派工。
- **破坏性变更**：T3 ACP 不加载未绑定 `swarm/4`、实例与项目范围的会话。恢复时只查原回执，不重发命令。Demo 缺少会话绑定时不再从孤立回执自动补绑。

- `swarmctl evidence` 只导出 `schema="swarm/4"`，绑定 Run、Goal、修订、基线和核验后的交付哈希。旧数字 schema 不再作为验收证据。
- 双机稳定性门禁移除 `--stop-usd`，上游额度不足或运行限额触顶即停止。`workbench.py` 只查询原生 Demo 会话。
- 每个平台的发布产物附带与二进制摘要绑定的 CycloneDX 模块清单；标签、提交或版本不符时拒绝发布。
- 引擎改用统一的存储事务、回执状态处理与执行器分派。拒绝只有空白理由的总控决策，未知任务种类不再进入总控，Worker 清理失败不标记成功。
- 拆分引擎、SQLite、调度、授权、路由、Worker 诊断、租约和交付审查，公开 `pkg/protocol` 与 `pkg/client`。参见[代码地图](docs/runtime-packages.md)。
- 管理客户端仅接受严格的 `127.0.0.1:端口`，写入响应丢失时按原键核销。**破坏性变更**：仅接受 `swarm/4`、SQLite user_version 4 和同版证据。配置和握手要求显式 Codex / Jcode / Magpie 绑定。仅支持全新安装或同版恢复，不自动迁移。
- 补充公开仓库治理文件、白底架构图和执行流程图。
- 统一当前 `swarm/4` 发布状态说明。
- 将 Go module 迁移到 `github.com/jyniki/swarm-runtime`。**安装路径变更**：根包不再可安装，使用 `go install ./cmd/swarmctl`，命令名改为 `swarmctl`。

## 版本规则

- `0.x` 版本允许公开 API、配置和 CLI 发生破坏性变化，但必须在这里记录。
- `1.0.0` 之后，破坏性变化需要迁移说明或明确声明不支持迁移。
- Runtime 协议版本与产品版本独立。协议不匹配时拒绝连接，不自动迁移旧状态。
