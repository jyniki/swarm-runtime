# Swarm Runtime 错误码

Runtime 的失败响应使用 JSON 对象：

```json
{"code":"stale_revision","error":"stale commander epoch or task revision"}
```

`code` 是稳定机器字段，`error` 是面向人的脱敏说明。客户端必须按 `code` 分支处理，不能解析 `error` 文本。未知代码按 `internal_error` 处理并停止自动重试。

| code | 含义 | 客户端动作 |
|---|---|---|
| `bad_request` | 请求结构、参数、游标或键不合法 | 修正输入后重新提交，不重放原副作用 |
| `unauthorized` | 管理令牌或 Studio 授权无效 | 重新核对授权，不读取业务缓存 |
| `contract_mismatch` | 协议、配置、状态或能力不匹配 | 只显示诊断，拒绝业务读写和派工 |
| `instance_mismatch` | 请求指向了不同 Runtime 实例 | 清除当前连接上下文，重新握手 |
| `not_found` | 项目、Run 或资源不存在 | 刷新授权范围，不猜测资源身份 |
| `conflict` | 同键异意图、状态冲突或并发占用 | 查询当前快照和原回执，不自动重发 |
| `authorization_denied` | 当前主体没有该项目或动作权限 | 显示所需授权，禁止降级执行 |
| `stale_revision` | 目标修订、计划修订、代次或基线已变化 | 重新读取快照，旧动作不可重放 |
| `unknown_receipt` | 原操作结果暂时无法确认 | 只按原幂等键查询，禁止重新派工 |
| `project_identity_mismatch` | 真实根、来源、基线或软链解析改变 | 停止执行，重新核对项目身份 |
| `budget_exhausted` | 请求、尝试、时间或资源限制已到 | 停止该操作，保留已有证据 |
| `delivery_not_verified` | 交付缺少验证、哈希或审查证据 | 不标记完成，不合并或发布 |
| `unavailable` | Runtime、节点或上游暂时不可用 | 可在无副作用前提下重连，写操作先查回执 |
| `internal_error` | 未分类服务错误 | 保留诊断，停止自动重试 |

所有错误码都适用于 CLI、HTTP/SSE、Studio 和客户端回执查询。ACP、MCP 和 Multica 适配器可以使用各自的协议错误封装，但不得改变上述 Runtime 语义。
