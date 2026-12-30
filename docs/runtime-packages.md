# Runtime 代码地图

从 `cmd/swarmctl/main.go` 进入。`swarmctl`、`swarm`、`swarmd` 和 `swarm-mcp` 是同一个程序；安装别名不启动第二个协调器。进程入口处理信号、文件权限掩码和别名，`internal/engine.RunCLI` 只负责命令路由；初始化、服务生命周期、诊断和 Run 查询分别位于 `cli_init.go`、`cli_server.go`、`cli_diagnostics.go` 和 `cli_queries.go`。`serve` 持有实例锁，工作台通过 HTTP/SSE、ACP 或 MCP 接入。

| Go 包 | 负责什么 | 不负责什么 |
| --- | --- | --- |
| `pkg/protocol` | `swarm/6`、请求大小上限、Command、Event、Receipt、Turn、TurnPage | Run 内部状态、凭据、数据库结构 |
| `pkg/adapter` | Commander、Worker、Provider 的公开适配器接口和绑定名 | 具体进程、调度状态、授权和 SQLite |
| `pkg/client` | 可信管理程序的本机 HTTP 请求、握手及 HTTP 状态错误 | 工作台授权、持续 SSE 订阅、自动重试 |
| `internal/auth` | Bearer 鉴权、实例标识、协议请求头 | 项目与具体动作授权 |
| `internal/engine` | 唯一协调循环、命令与项目授权、执行编排和交付判定 | 向外部 Go 调用方暴露运行状态对象 |
| `internal/lifecycle` | Goal 决策过期与修订、返工上限、命令和回执的代次检查、暂停与取消 | SQL、文件写入、发起重试 |
| `internal/controller` | 解析并校验总控决策的 JSON 和非空理由 | 选择模型、启动进程或修改权限 |
| `internal/workspace` | 工作区文件检查、隔离复制、软链和 Git 元数据边界 | 选择项目、启动 Worker 或合入主分支 |
| `internal/plan` | 任务图、范围和候选规则 | 启动进程 |
| `internal/scheduler` | 根据负载和上次服务位置排序 | 管理队列、开第二个调度循环 |
| `internal/store` | SQLite 连接与独占锁、Run 和 Goal 写事务、会话、事件、对话、侧问、授权查询与维护读取 | 决定 Run 的业务状态转换 |
| `internal/routing` | 根据任务结构判定目标档位、校验端点与模型绑定 | 按角色选择推理档位或替换模型 |
| `internal/modelkit` | 模型能力注册、目标档位映射、协议适配与推理用量观测 | 决定任务复杂度、派工、合并或更改用户配置 |
| `internal/workers` | 子进程退出状态与 Jcode 诊断计数 | 发起模型请求或保留原始工具内容 |
| `internal/recovery` | 租约写入时序、心跳、未知结果标识 | 根据过期租约自动重发 |
| `internal/delivery` | 补丁分段、预览限制和审查行锚点 | 自动验收、合并或发布 |

## 从一次命令追到它的证据

1. `pkg/client` 使用相同的地址和实例标识先查 `health`。服务端 `internal/engine/api.go` 在处理请求体前检查访问令牌、协议和实例。工作台通过 `client_api.go` 再核项目授权。
2. `internal/engine/commands.go` 校验幂等键，`lifecycle.Run.Allow` 核对当前代次、修订与未决副作用。引擎组织 `store.Tx` 的操作顺序；所有生产 SQL 由 `internal/store` 执行，原始数据库连接和事务句柄只在包内可见。Goal、Run、事件、会话、原始回执和可见对话一次提交，最终事件写入失败则一起回滚。
3. `internal/engine/engine.go` 保持唯一调度循环。`scheduler.FairOrder` 只计算顺序。`recovery.Supervise` 在执行前取得租约，结果未知时交回引擎核销。
4. `internal/engine/adapters.go` 在启动时解析显式 Commander、Worker、Provider 绑定；`dispatch.go` 根据任务种类选择 Registry 中的本地或远端 Worker、集成或总控执行器。总控与集成仅在协调端运行，未知类型和未注册节点拒绝执行。`commander.go` 负责构造快照和审核计划，`codex.go` 负责 Codex 请求，`relay.go` 负责请求转发与证据收集，`internal/routing/task.go` 负责本地判档，`native_provider.go` 通过 `internal/modelkit` 适配生成请求。`worker_workspace.go` 按 Git 基线创建隔离目录、应用依赖、检查实际输出并回收；LayerFS 先卸载，随后回收临时 Worktree。远端传输、节点回执和模型策略校验留在 `remote.go`；候选 Git 发布、确认、抓取和范围核验集中在 `candidate.go`，不与 SSH/节点传输混在同一文件。
5. `internal/engine/receipts.go` 让实时执行、重启恢复和远端核销使用同一回执规则。结果未知时保留原尝试，取消或旧代次结果不能触发新的交付；重复缺口不构成默认停止条件。
6. `internal/engine/delivery_feedback.go` 先绑定交付哈希，再调用 `delivery.Matches` 核对不可变补丁中的文件、行及方向。验收与合并独立。

## Go 管理客户端

仅在可信本机进程使用 `client.NewAdmin`。`address` 为 `127.0.0.1:端口`，`token` 由调用方从私有实例取得。工作台使用各自的授权描述文件，不能向渲染层提供管理员令牌。

```go
package monitor

import (
    "context"
    "encoding/json"

    "github.com/jyniki/swarm-runtime/pkg/client"
    "github.com/jyniki/swarm-runtime/pkg/protocol"
)

func Receipt(ctx context.Context, address, token string) (protocol.Receipt, error) {
    var receipt protocol.Receipt
    c, err := client.NewAdmin(address, token)
    if err != nil { return receipt, err }
    data, err := c.Call(ctx, "receipts/task-001", nil, "")
    if err != nil { return receipt, err }
    err = json.Unmarshal(data, &receipt)
    return receipt, err
}
```

`Call` 路径相对 `/v1/`。空载荷为 GET，非空为 POST，最后一个参数是原操作键。`errors.As` 可提取 `*client.HTTPError`；服务返回成功但握手不符合当前协议、实例或管理员能力时，返回 `client.ErrContract`。写请求失去响应时，先按原键查询回执。管理端查询直接返回回执；Studio 授权端返回附带原回执的当前快照，见[对话与回执](turns.md)。

## 修改后的验证

`make verify` 执行竞态检测、静态检查和依赖校验。`integrations/test_boundaries.py` 检查 Go 生产依赖图：引擎不直接导入 SQL，公开包和策略包不依赖引擎或 SQLite。测试通过单独的连接在临时实例注入触发器，验证事务失败后的回滚。`make acceptance` 还会启动隔离实例，用合成请求和临时 Git 仓库检查故障恢复及交付。涉及构建路径时再运行 `make release-check RELEASE_DIR=/绝对路径/未使用的目录`。只有干净提交的 `preflight_only=false` 能证明候选与该提交绑定。详见[发布检查](release.md)。
