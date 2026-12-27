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
  "provider_profile": "native",
  "providers": {"controller":"https://controller.example/v1", "worker":"https://worker.example/v1", "controller_model":"your-provider/your-controller-model", "worker_model":"your-provider/your-worker-model"},
  "controller_group": "group/swarm-controller",
  "worker_group": "group/swarm-worker"
}
```

- `commander_adapter=codex`：总控适配器提交规划、评审、交接或候选选择决策，Engine 校验决策并控制集成与持续修复、重规划。一个 Run 只有一个有效总控。
- `worker_adapter=jcode`：Worker 适配器只执行 Runtime 已批准的任务和文件范围，返回文本与会话标识，Engine 单独核对路由、候选和证据。它不能修改任务图或扩大范围。
- `provider_profile=native`：模型提供方适配器负责策略预检与上游请求，Engine 持有 Relay、请求预算和证据；取消通过上下文传播。Runtime 根据本地判档建议映射可用档位，详见[原生路由](model-chain.md)。

`GET /v1/health` 节选（声明目标策略，不访问模型服务，不证明额度、实际出口或生效档位）：

```json
{
  "adapters": {
    "commander": "codex",
    "worker": "jcode",
    "provider": "native"
  },
  "routing_policy": {
    "policy_version": "native/3",
    "controller_group": "group/swarm-controller",
    "worker_group": "group/swarm-worker",
    "controller_model": "your-provider/your-controller-model",
    "worker_model": "your-provider/your-worker-model",
    "classifier": "swarm/task-v1",
    "effort": "auto",
    "routing": "order",
    "stays": "turn"
  }
}
```

客户端必须在读取项目、订阅事件或提交 Run 之前核对协议、实例、能力、适配绑定和 `routing_policy`。`policy_version` 必须是 `native/3`。两个模型必须同时为 `unknown`（未配置）或全部符合[模型命名规则](model-chain.md)。适配绑定不匹配只返回诊断，不读取旧缓存，不迁移状态，不派工。

## 总控决策

规划、评审、交接和候选选择都返回单个 UTF-8 JSON 对象。例如，明确拒绝一次评审：

```json
{"accepted":false,"reason":"缺少空输入的验收结果","tasks":[],"selections":{}}
```

四个顶层字段均须出现一次。`accepted` 是布尔值，`reason` 必须有正文。每项任务都要显式给出 `write` 和 `depends` 数组；只读任务使用 `write: []`，没有依赖使用 `depends: []`。候选组名称区分大小写。所有层级均拒绝 `null`、重复键和未声明的结构字段，不能靠后一个值改写先前的决定、写入范围或候选选择。解析失败不返回可使用的决策；语法合法后仍需核对任务图、写入范围、候选归属与授权。

## 一次模型请求

```text
工作台 → HTTP/SSE、ACP 或 MCP
       → Runtime Auth / Project Grant / Idempotency
       → Engine 单调度器
       → Commander 或 Worker Adapter
       → Native Provider Relay
       → 固定模型组
```

以下为一份配置示例，模型名由实例指定：

```text
Codex → group/swarm-controller → instance-selected controller model
Jcode → group/swarm-worker    → instance-selected worker model
Task assessment → swarm/task-v1 (local); effort=auto, stays=turn
```

内建策略只判断当前轮推理强度。请求档位、本地判档建议、原生路由发送、服务报告的生效档位和模型分开保存；未知值保持 `unknown`，不从角色、默认值或出口倒推。模型不可用时 Run 阻塞，不跨模型静默回退。

回执必须包含 `effective_effort`。非 `unknown` 值只接受[单一服务响应头](model-chain.md)声明的有效档位，且请求成功、生成完成、模型匹配。客户端拒绝缺字段或矛盾的证据；回环测试不能作为真实供应商证明。

## 开源接入方式

### 作为工作台客户端

`pkg/client.NewAdmin` 仅供可信本机管理程序使用，要求 `admin` 能力。工作台使用各自受限的 HTTP/SSE 授权或原生 ACP、MCP 适配。受限 HTTP 客户端必须：

1. 先用 `GET /v1/health` 验证 `version=4.0.0-alpha.5`、`protocol=swarm/4`、实例和能力。发行版本缺失或不同即停止，不继续读取项目或发送命令。
2. 核对 `adapters`、`routing_policy` 和客户端身份，拒绝管理员能力。
3. 使用项目授权描述符中的项目 ID、基线和权限，不提交路径或自报聊天身份。
4. 为每个写请求提供稳定 `Idempotency-Key`，断线先查回执再决定下一步。

客户端只展示 Runtime 的快照、事件、证据和交付；不能维护第二套调度状态。

### 作为 Agent 适配器

在 Runtime 内增加适配器时，必须实现 `pkg/adapter` 的契约，并由启动时的 Registry 显式注册。适配器只接收结构化请求，返回结构化结果和证据：

- `Commander.Decide` 返回原始决策 JSON，不直接写项目。
- `Worker.Execute` 接收基于核验基线准备的隔离目录、工具、任务和写范围，不创建 Run、不合并、不发布。
- `Provider.Probe` 返回配置指纹与分项诊断，`Provider.Generate` 只接收已限定模型组和轮次的生成请求，由调用方关闭响应流，不改变 Runtime 的授权、预算和状态转换。

新适配器需要新的当前契约和独立验收后才能成为发行版绑定。当前版本不会读取旧配置字段，也不接受运行时临时切换或隐式回退。

### 作为远端执行节点

远端节点通过 Git 同版检出和 `node-exec` 受控回执接入，任务和节点配置都必须携带相同的三项 Adapter 绑定。请求携带当前协议、实例、任务指纹、基线和模型策略；节点核验来源、基线和授权后运行本地 Worker，回传一次性回执。网络断开时保留原尝试，先按原 ID 核销，不使用新 ID 重放未知任务。

## 版本边界

`swarm/4` 只支持全新实例和同版恢复。旧协议、旧配置、旧 SQLite 状态和旧证据格式直接拒绝；没有迁移或覆盖路径。适配器、工作台和远端节点必须使用同一当前协议，产品版本可以独立发布。
