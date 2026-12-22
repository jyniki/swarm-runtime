# Agent 与模型适配契约

Swarm Runtime 只维护一套调度器、状态库和证据链。工作台、Agent 和模型都通过显式适配边界进入 Runtime；它们不能自行创建 Run、派 Worker、写 SQLite、调用 Git/SSH 或绕过幂等与授权。

## 当前绑定

当前发行版只接受下面三项绑定，缺少任意一项或填写其他值都会在启动前拒绝：

```json
{
  "format": "swarm/4",
  "commander": "codex",
  "commander_adapter": "codex",
  "worker_adapter": "jcode",
  "provider_profile": "magpie",
  "magpie": "http://127.0.0.1:3425/v1",
  "controller_group": "group/swarm-controller",
  "worker_group": "group/swarm-worker"
}
```

- `commander_adapter=codex`：总控适配器负责调查、规划、集成、评审和有限重规划。一个 Run 只有一个有效总控。
- `worker_adapter=jcode`：Worker 适配器只执行 Runtime 已批准的任务和文件范围，返回统一结果、路由记录和证据。它不能修改任务图或扩大范围。
- `provider_profile=magpie`：模型提供方适配器负责预检、Relay、取消、路由证据和用量关联。Runtime Core 不直接选择模型档位。

`GET /v1/health` 会返回：

```json
{"adapters":{"commander":"codex","worker":"jcode","provider":"magpie"}}
```

客户端必须在读取项目、订阅事件或提交 Run 之前核对协议、实例、能力和适配绑定。适配绑定不匹配只返回诊断，不读取旧缓存，不迁移状态，不派工。

## 一次模型请求

```text
工作台 → HTTP/SSE、ACP 或 MCP
       → Runtime Auth / Project Grant / Idempotency
       → Engine 单调度器
       → Commander 或 Worker Adapter
       → Magpie Provider Relay
       → 固定模型组
```

当前路由固定为：

```text
Codex → group/swarm-controller → openai/gpt-6.3-astra
Jcode → group/swarm-worker    → deepseek/deepseek-flash
两组：classifier=jevgo/jev-latest, effort=auto, stays=turn
```

Jev 只判断当前轮推理强度。请求档位、分类建议、网关发送、可观测生效档位和实际服务模型分开保存；未知值保持 `unknown`，不从角色、默认值或出口倒推。模型不可用时 Run 阻塞，不跨模型静默回退。

## 开源接入方式

### 作为工作台客户端

使用 `pkg/client` 或 HTTP/SSE、ACP、MCP 公开入口。客户端必须：

1. 先用 `GET /v1/health` 验证 `protocol=swarm/4`、实例和能力。
2. 核对 `adapters` 与当前产品支持矩阵。
3. 使用项目授权描述符中的项目 ID、基线和权限，不提交路径或自报聊天身份。
4. 为每个写请求提供稳定 `Idempotency-Key`，断线先查回执再决定下一步。

客户端只展示 Runtime 的快照、事件、证据和交付；不能维护第二套调度状态。

### 作为 Agent 适配器

在 Runtime 内增加适配器时，必须实现 `pkg/adapter` 的契约，并由启动时的 Registry 显式注册。适配器只接收结构化请求，返回结构化结果和证据：

- Commander 返回计划或评审结果，不直接写项目。
- Worker 接收已校验的任务、基线和写范围，不创建 Run、不合并、不发布。
- Provider 负责上游请求、取消和可核实的路由/用量信息，不改变 Runtime 的授权、预算和状态转换。

新适配器需要新的当前契约和独立验收后才能成为发行版绑定。当前版本不会读取旧配置字段，也不接受运行时临时切换或隐式回退。

### 作为远端执行节点

远端节点通过 Git 同版检出和 `node-exec` 受控回执接入，任务和节点配置都必须携带相同的三项 Adapter 绑定。请求携带当前协议、实例、任务指纹、基线和模型策略；节点核验来源、基线和授权后运行本地 Worker，回传一次性回执。网络断开时保留原尝试，先按原 ID 核销，不使用新 ID 重放未知任务。

## 版本边界

`swarm/4` 只支持全新实例和同版恢复。旧协议、旧配置、旧 SQLite 状态和旧证据格式直接拒绝；没有迁移或覆盖路径。适配器、工作台和远端节点必须使用同一当前协议，产品版本可以独立发布。
