# Runtime 代码地图

从 `cmd/swarmctl/main.go` 进入。`swarmctl`、`swarm`、`swarmd` 和 `swarm-mcp` 是同一个程序；安装别名不启动第二个协调器。进程入口处理信号、文件权限掩码和别名，`internal/engine.RunCLI` 解析命令。`serve` 持有实例锁，工作台通过 HTTP/SSE、ACP 或 MCP 接入。

| Go 包 | 负责什么 | 不负责什么 |
| --- | --- | --- |
| `pkg/protocol` | `swarm/3`、请求大小上限、Command、Event、Receipt、Turn、TurnPage | Run 内部状态、凭据、数据库结构 |
| `pkg/client` | 可信管理程序的本机 HTTP 请求、握手及 HTTP 状态错误 | 工作台授权、持续 SSE 订阅、自动重试 |
| `internal/auth` | Bearer 鉴权、实例标识、协议请求头 | 项目与具体动作授权 |
| `internal/engine` | Goal、Run、命令准入与授权、执行、事务和交付判定 | 向外部 Go 调用方暴露运行状态对象 |
| `internal/plan` | 任务图、范围和候选规则 | 启动进程 |
| `internal/scheduler` | 根据负载和上次服务位置排序 | 管理队列、开第二个调度循环 |
| `internal/store` | SQLite 初始化、严格校验、协调器锁与连接生命周期 | 决定 Run 的业务状态转换 |
| `internal/routing` | 双组绑定、回环地址、Jev 策略和组描述校验 | 执行 Magpie 命令或更改用户配置 |
| `internal/workers` | 子进程退出状态与 Jcode 诊断计数 | 发起模型请求或保留原始工具内容 |
| `internal/recovery` | 租约写入时序、心跳、未知结果标识 | 根据过期租约自动重发 |
| `internal/delivery` | 补丁分段、预览限制和审查行锚点 | 自动验收、合并或发布 |

## 从一次命令追到它的证据

1. `pkg/client` 使用相同的地址和实例标识先查 `health`。服务端 `internal/engine/api.go` 在处理请求体前检查访问令牌、协议和实例。工作台通过 `client_api.go` 再核项目授权。
2. `internal/engine/commands.go` 校验幂等键与修订。`store.go` 和 `turns.go` 把状态、事件、原始回执及可见对话放入同一事务。事务跨多种业务记录，因此仍由引擎组织。
3. `internal/engine/engine.go` 保持唯一调度循环。`scheduler.FairOrder` 只计算顺序。`recovery.Supervise` 在执行前取得租约，结果未知时交回引擎核销。
4. `internal/engine/delivery_feedback.go` 先绑定交付哈希，再调用 `delivery.Matches` 核对不可变补丁中的文件、行及方向。验收与合并独立。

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

`make verify` 执行竞态检测、静态检查和依赖校验。`make acceptance` 还会启动隔离实例，用合成请求和临时 Git 仓库检查故障恢复及交付。涉及构建路径时再运行 `make release-check RELEASE_DIR=/绝对路径/未使用的目录`。只有干净提交的 `preflight_only=false` 能证明候选与该提交绑定。详见[发布检查](release.md)。
