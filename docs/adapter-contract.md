# Agent 与模型适配契约

Swarm Runtime 只维护一套调度器、状态库和证据链。工作台、Agent 和模型都通过显式适配边界进入 Runtime；它们不能自行创建 Run、派 Worker、写 SQLite、调用 Git/SSH 或绕过幂等与授权。

## 当前绑定

`swarm-adapter/4` 将 Agent、Provider、Model 和 Task 分开。Agent 负责执行；Provider 是模型名的第一段，Model 是完整限定名；Task 的范围、依赖与验收要求决定本轮推理目标。模型按实例指定，不随任务切换。

`config.json` 节选。保留 `swarmctl init` 生成的其余字段，替换两个服务地址和模型名。`provider_profile` 标识 Runtime 内置的适配器，不是供应商名称。

```json
{
  "format": "swarm/6",
  "commander_adapter": "codex",
  "worker_adapter": "jcode",
  "provider_profile": "native",
  "providers": {
    "controller": "https://controller.example/v1",
    "worker": "https://worker.example/v1",
    "controller_model": "openai/controller",
    "controller_protocol": "responses",
    "worker_protocol": "chat/completions",
    "worker_model": "deepseek/worker"
  }
}
```

- `commander_adapter=codex`：总控提交规划、评审、交接或候选选择决策。Engine 校验决策，控制集成、修复与重规划。每个 Run 只有一个有效总控。
- `worker_adapter=jcode`：Worker 只执行批准的任务和文件范围，返回文本与会话标识。Engine 核对路由、候选和证据。
- `provider_profile=native`：内置适配器负责策略预检与生成，Engine 管理请求许可、取消和证据。详见[原生路由](model-chain.md)。

`GET /v1/health` 节选。这里声明配置，不探测工具或模型，不证明额度、实际出口或生效档位。

```json
{
  "adapters": {"commander": "codex", "worker": "jcode", "provider": "native"},
  "routing_policy": {
    "policy_version": "native/7",
    "controller": {"agent": "codex", "provider": "openai", "model": "openai/controller", "protocol": "responses"},
    "worker": {"agent": "jcode", "provider": "deepseek", "model": "deepseek/worker", "protocol": "chat/completions"},
    "classifier": "swarm/task-v2",
    "effort": "auto"
  }
}
```

客户端在读取项目、订阅事件或提交 Run 前核对协议、实例、能力、适配绑定和 `routing_policy`。两端的 `provider` 都必须与各自[模型名](model-chain.md)首段一致。对自定义供应商，客户端必须逐字比较前缀；仅通过 JSON Schema 不能证明任意两个字段的值一致。未配置时两端的 `provider` 和 `model` 全为 `unknown`，`agent` 与 `protocol` 不变。绑定不匹配只返回诊断，不读取旧缓存，不迁移状态，不派工。

`swarmctl doctor` 的 `routing` 单独报告 `provider_version`、`classifier`、`effort` 和两端诊断。每端列出 `agent`、`provider`、`protocol`、`expected_model`、`reasoning_levels` 和 `status`。只有路由预检成功时才提供 `policy_fingerprint`。诊断的档位列表表示本地映射能力，不是上游验收结果。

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
       → Codex 或 Jcode
       → 原生适配器与 ModelKit
       → 实例指定的模型服务
```

总控必须声明 `controller_protocol=responses`，Jcode 的 `worker_protocol` 按[模型接入](model-chain.md)单独绑定，远端按 `worker/4` 校验。以上述配置为例，Codex 通过 Responses 请求 `openai/controller`，Jcode 通过 Chat Completions 请求 `deepseek/worker`。请求正文分别发送 `controller` 和 `worker`。二者都由 `swarm/task-v2` 按任务判档。

内建策略只判断当前轮推理强度。请求档位、本地判档建议、原生路由发送、服务报告的生效档位和模型分开保存；未知值保持 `unknown`，不从角色、默认值或出口倒推。模型不可用时 Run 阻塞，不跨模型静默回退。

`swarm/6` 的每条模型回执必须包含 `mapped_effort`、`reported_effort`、`reasoning_tokens`、`effort_issue`、`evidence_source` 和 `effective_effort`。映射由模型前缀决定，不由适配器角色决定。[字段与来源优先级](model-chain.md#观测边界)适用于本机、远端和工作台。对于 `effective_effort`，非 `unknown` 值只接受[单一服务响应头](model-chain.md)声明的有效档位，且请求成功、生成完成、模型匹配。客户端拒绝缺字段或矛盾的证据；回环测试不能作为真实供应商证明。

## 开源接入方式

### 作为工作台客户端

`pkg/client.NewAdmin` 仅供可信本机管理程序使用，要求 `admin` 能力。工作台使用各自受限的 HTTP/SSE 授权或原生 ACP、MCP 适配。受限 HTTP 客户端必须：

1. 先用 `GET /v1/health` 验证 `version=4.0.0-alpha.7`、`protocol=swarm/6`、实例和能力。按[健康响应契约](swarm-6-schema.json)核对协调器身份、适配器和模型绑定。管理端必须含 `admin` 能力及 `workers`、`running` 字段；项目端必须含 `client`、`demo` 且不得有 `admin`。能力不可重复。两种响应不能混用。缺少必填字段、多余字段或值不匹配时停止，不继续读取项目或发送命令。
2. 核对 `adapters`、`routing_policy` 和客户端身份，拒绝管理员能力。
3. 使用项目授权描述符中的项目 ID、基线和权限，不提交路径或自报聊天身份。
4. 为每个写请求提供稳定 `Idempotency-Key`，断线先查回执再决定下一步。

客户端只展示 Runtime 的快照、事件、证据和交付；不能维护第二套调度状态。

Studio 要求健康响应同时声明 `node_probe`、`repair_evidence_v3`，表示支持这两项契约，不代表具体项目获权。缺少任一能力时停止在握手。`repair_evidence_v3` 在 Studio 快照中为已完成且通过的写任务和复用记录提供 `result.sha256`（候选补丁摘要）。`reused_from` 指向上一计划的同任务来源；沿链核对尝试、节点、代次、文件和摘要。远端来源的 `node` 保持原节点名，`git_ref` 和 `commit` 仅取自原始 Worker，不得把复用计为新调用或新发布。Studio 将[节点授权与检查](dual-node.md#studio-检查节点)分开，按 `node_access` 展示配置，按本次响应展示状态。修复记录使用[目标契约](goal-contract.md)的 `defect`、`progress`、`reason` 和 `strategy`，不能根据是否发起了下一次尝试推断已修复。

### 作为 Agent 适配器

在 Runtime 内增加适配器时，必须实现 `pkg/adapter` 的契约，并由启动时的 Registry 显式注册。适配器只接收结构化请求，返回结构化结果和证据：

- `Commander.Decide` 返回原始决策 JSON，不直接写项目。
- `Worker.Execute` 接收基于核验基线准备的隔离目录、工具、任务和写范围，不创建 Run、不合并、不发布。
- `Provider.Probe` 返回配置指纹与分项诊断，`Provider.Generate` 只接收已绑定 Agent、模型与本轮推理目标的生成请求，由调用方关闭响应流，不改变 Runtime 的授权、预算和状态转换。

新适配器需要新的当前契约和独立验收后才能成为发行版绑定。当前版本不会读取旧配置字段，也不接受运行时临时切换或隐式回退。

### 作为远端执行节点

远端节点通过 Git 同版检出和 `node-exec` 受控回执接入，任务和节点配置都必须携带相同的三项 Adapter 绑定。请求携带当前协议、实例、任务指纹、基线和模型策略；节点核验来源、基线和授权后运行本地 Worker，回传一次性回执。网络断开时保留原尝试，先按原 ID 核销，不使用新 ID 重放未知任务。

## 版本边界

`swarm/6` 只支持全新实例和同版恢复。旧协议、旧配置、旧 SQLite 状态和旧证据格式直接拒绝；没有迁移或覆盖路径。适配器、工作台和远端节点必须使用同一当前协议，产品版本可以独立发布。
