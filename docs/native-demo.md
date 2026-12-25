# 原生工作台试点 · 执行记录与操作说明

> 当前构建只支持 `swarm/4`。本文中的旧版日期、历史样本和合成宿主说明仅用于追溯，不能代替当前 Runtime 4 / Studio 0.10 的独立验收。当前状态以 [`docs/release-4.md`](release-4.md) 为准。

Orca 固定动作 Demo 只接受同一发行包的 `4.0.0-alpha.2`。安装器在私有临时目录核对 `version`、`swarm/4`、`native/3`、任务判档器 `swarm/task-v1` 和 `group/swarm-controller` / `group/swarm-worker`。这个 Demo 不需要模型凭据，`route-check` 应仅报告两个通道都缺少端点。预检不通过时不创建目标目录。

**产品流程与联调不同**：任选一端独立使用，结果回原入口。本文的三端轮换是可选互操作实验，不能代替单端完整开发验收。见 [路线图](../ROADMAP.md) 与 [Studio 设计](studio.md)。

## 当前原生身份预检（Goal 与固定 Demo）

在目标 Bot 的聊天上下文内执行 `swarmctl orca-mcp --bot <固定 UUID> --project demo --check`，仅检查宿主身份，不读写 Runtime 状态、不校验项目授权、不发起模型请求。不可与 `--allow-runs` 同用。成功只显示 `identity_verified` 与脱敏 `reference`；分别在 A、B、A 核对引用不同、切回一致。外部终端可用 `orca bot chats --bot <名称>` 盘点，指定查询对象不能证明调用者身份。

两个入口均逐次向本机 Orca 查询当前聊天和 Bot 清单，要求两次 `_meta.runtimeId` 相同、当前聊天唯一且未关闭、Bot 名和固定 UUID 一一对应且 `paused=false`。宿主在两次查询之间重启则拒绝，当次不自动重试；完整重启后同一身份的引用保持稳定。预检不能替代真实 MCP 子进程中的双聊天冷启动；用户只说“查看进度”时应发现只读 `goal_status`，未绑定不得改调 `goal_start`。

## 原生 Goal 连接诊断

在与 MCP 相同的本机 Bot 聊天环境中运行，使用已登记的独立 Demo 及对应的 `SWARM_HOME`、`SWARM_ADDR`：

```sh
swarmctl orca-mcp --bot "$BOT_UUID" --project demo --check-runtime
```

该命令先核对宿主身份，再检查本地 Orca 项目授权、Git 根目录、来源与基线、实例和服务健康。只访问 Runtime 的健康接口，不读取 Run、不派工、不调用模型。`runtime_verified` 表示当前握手成功；`control_granted` 只描述本机项目控制授权，并不启用启动工具，也不保证模型可用。`--check`、`--check-runtime` 和 `--allow-runs` 互斥。授权文件与令牌均留在本机，不要粘贴到聊天。

| 结果 | 下一步 |
|---|---|
| `no active chat` / `Orca host context unavailable` | 回到目标 Bot 的原生聊天；按名称查询聊天列表不能建立调用者身份。 |
| `configuration` / `instance_mismatch` / `contract_mismatch` | 核对同一安装的目录、实例、协议和模型适配器。不要覆盖旧数据。 |
| `unauthorized` / `authorization_denied` | 由实例所有者核对本机凭据与项目授权；不要改用别的项目或自动补权限。 |
| `project_identity_mismatch` | 核对项目软链、仓库来源和授权时的提交。 |
| `unavailable` | 无法确认任务状态。先恢复服务或存储连接，再查原聊天，禁止根据错误重新派工。 |
| `no authorized goal in this chat` | 仅当 Runtime 明确返回当前聊天未绑定时显示；查询到此结束。 |

当前管理接口 `GET /v1/orca/{ref}` 成功返回 `bound` 和 `id`，无绑定时分别为 `false` 和空字符串；存储查询失败返回 HTTP 503。两个字段必须各出现一次且类型正确。缺失、重复、值为 `null`、大小写不符、额外字段、字段矛盾或 Run ID 不一致时，客户端返回 `contract_mismatch`，不会把不完整的回复解释成空聊天。

## 本轮增量 · 2026-12-18

- **Orca**：默认仍用显式代号。分支的专属启动器可选 `swarm-demo-mcp --native-bot <本机测试 Bot UUID> --orca-cli /usr/local/bin/orca`。参数只在安装时由操作者指定，不由模型填写。此模式每次工具调用都向本机 CLI 查询当前聊天，要求恰有一条未关闭的 `self=true`，并以本机 Bot 名唯一匹配预先固定的 UUID。工具不接受 `conversation`，也不向 Runtime 转发聊天文本。原生与显式绑定分属独立命名空间，不能隐式迁移。只适用于隔离单机试点，不作为跨租户鉴权。
- **Orca 证据边界**：真实 CLI 从外部查询，唯一主聊天 `self=false`，无上下文调用启动和查询均被拒绝，新增 0 个 Run。合成 CLI 在同一 stdio 连接切换两条聊天，得到两个独立 Run；切回首条复用原结果，错误 Bot、无当前聊天、多个当前聊天和已关闭均拒绝。实际 Bot 的 MCP 子进程能否继承逐聊天上下文仍未知；若宿主共用一个固定上下文，不能启用自动绑定。先用独立实验安装验证两个真实聊天，不改现有 Bot。
- **T3**：原生中断、拒绝后零执行连接、运行中停止与恢复、同一线程多 Run 均已通过独立宿主专项，见 [ACP 验收](acp.md)。
- **Multica**：仅隔离实验显式设置 `write_receipts=true`。Profile 核实当前任务、工作区、项目与指派，再由原生 Agent 写入 `[swarm-demo:v1]` 回执。重投后核查同一个评论 ID、来源任务和 Run；合成提及触发的宿主任务返回 `SWARM_IGNORED`，没有派工或附加评论。取消无成功回执。仅结束附加 Profile 进程时由其脱离，原 Orca 任务仍完成 Worker 与复验。显式取消要求[独立本机确认命令](multica.md)复核成员身份、工作区、Agent、Issue、任务及原始 Run 后写入一次性 `0600` 回执。缺少这个独立确认源时不转发取消。v0.16.1 原生幂等键的保留期为 7 天，超窗未验证；这项限制与 Runtime 的 Run 去重分开。
- **三端联调**：使用真实 T3 服务、临时 Multica 和显式代号的 Orca MCP 启动器，三种来源共 3 个独立 Run，每轮仅一次 Worker、一次集成。额外中断案例独立计数。仍缺 Orca 桌面聊天与另外两端在同一实例的联合验收。

## 本机 Orca 主聊天验收 · 2026-12-18

使用 `swarm bot` 的主聊天，显式会话代号 `orca-live-1218`。以下为本机时间和实际结果。没有使用业务项目。

|时间（上海）|操作|结果|
|---|---|---|
|10:29|首次 `demo_start`|返回 `b293bf83972980eec6175d30`，游标 14，`verified=true`|
|10:30|首次 `demo_status`|Bot 报告工具不可用；本轮不计成功|
|10:38|提示先发现专属工具，再查询 `after="14"`|同一 Run、游标 14，`events=[]`|
|10:40|相同会话再次 `demo_start`|同一 Run、游标 14，终态仍为 `awaiting_review`|

只读核对运行库：该代号绑定 1 条 Run，事件编号 8–14，只有 1 次创建、1 次 Worker 和 1 次集成，两者分别返回 `100 cases passed`。未自动批准。该结果验证显式代号下的同聊天去重；不证明跨聊天鉴权、原生聊天 ID 自动注入或工具发现始终可靠。

## 候选入口更新与验收分层 / 2026-12-18

- 候选包的 Demo 专属 MCP 在初始化时声明只读查询规则。`demo_status` 增加中英文检索词、“查看进度”标题和只读标记；`demo_start` 仅用于明确启动。`examples/swarm-demo/ORCA-BOT.md` 是行为建议，并未替换现有 Bot 的指令。该变更改善发现信息，不保证宿主一定检索或调用工具。
- `python3 -B integrations/orca/test_bridge.py` 验证了工具清单、无绑定查询不建 Run、重复启动复用 ID 和异会话拒绝。无绑定时不会退回启动操作。首次自然语言查询仍须在使用新构建的真实宿主中验收。
- 真实隔离 T3 已验证 Go ACP、同线程续聊与重启；实时取消和授权拒绝分别有协议级测试。详情见 `acp.md`。临时 Multica 实例已通过 Issue 指派、重派、取消，并与 T3 和模拟 Orca 的专属 MCP 进程完成三轮轮换。三款真实应用尚未共用同一协调器完成验收。

## 早期协议测试 / 2026-12-17（历史记录）

- **运行时会话**：`POST /v1/demo/session` 仅在 `demo_sessions=true` 且隔离配置满足条件时可用。限定唯一 `demo` 项目、无扫描根目录、无远端节点，执行本地固定动作 `verify` 和同名集成检查。用来源、环境、聊天或线程代号的哈希定位 Run。每个代号只绑定一次；多端附加要显式给出已有 `run_id`，不可覆盖冲突。`status` 不创建任务。相同来源并发重投 12 次仅创建一条记录；验证了数据库重开、不同环境和同名跨来源隔离、游标、绑定冲突与取消指令。
- **Orca / Multica**：专属 stdio MCP 只列出并接受 `demo_start` 和 `demo_status`。拒绝广域 `swarm_run` 及额外项目参数。已实测两个独立 MCP 进程与运行时的绑定、续读、去重。本机 Orca 的 `swarm bot` 已由所有者创建并完成专属工具绑定，真实主聊天已于 2026-12-18 完成同会话复验。未创建外部 Issue。专属工具是能力收敛，不是宿主沙箱：Bot 仍可能继承别的工具；会话代号不是认证凭据，不应用于多租户。
- **T3**：隔离的 T3 进程通过 `acpRegistry` 本地命令发起 `session/new`、连续两次 `session/prompt`；同一 Run 通过 100 个区间样例及集成复验。在已有绑定上支持 `session/load` 查询快照，尚未验证真实客户端重连后的完整历史回放。试点只识别 `SWARM_DEMO_CHECK` 和 `SWARM_DEMO_STATUS`，不支持任意模型提示或实时 ACP 取消。
- 状态 `awaiting_review` 与 `verified=true` 同时出现是预期结果。已通过测试，不代表人工批准。试点脚本不上传项目，不启用真实推理，不修改全局工作台设置。正式商业项目不在试点范围内。

## 当前固定动作 Demo 的全新安装

从当前源码根目录运行以下命令，`--root` 必须指向未使用的路径：

```sh
make build
python3 -B integrations/orca/test_bridge.py
python3 -B integrations/orca/install_demo.py --root "$HOME/.local/share/swarm-demo-4.0.0-alpha.2"
```

只在已授权的独立测试 Bot 中使用命令输出的启动器路径。安装器不修改 Orca，也不覆盖或迁移已有目录。旧 Bot 绑定不会自动换成新入口。每次请求都核对 `runtime-manifest.json` 和 `swarmctl` 摘要，清单缺失、契约不符或程序变化时拒绝执行。清单用于发现安装漂移，不能代替发行包签名。模拟聊天验证不算真实宿主验收。

## 同一隔离协调器联调（分支构建）

默认只运行 [Multica 单端验证](multica.md)。显式选择 `--interop` 后，`integrations/multica/lab.py` 使用与 Bot 相同的 `integrations/orca/swarm-demo-mcp` 入口文件。临时目录只包含本次 Demo，使用相同的 `state/`、`demo/` 和 `swarmctl`。启动脚本在自己的根目录读取 `shared.port`（仅当前用户可读的普通文件，内容仅为十进制端口）。存在标记时只连接 `127.0.0.1` 的指定协调器，不再自己启动或终止服务；不可达、健康检查超过 3 秒未响应、非法端口、软链等均拒绝。无标记时继续使用原按需启动方式。该标记由独立测试夹具管理，不能手动指向其他环境；示例未改动现有 Bot。

集成验证使用临时 Multica 服务、真实 T3 客户端及独立 Orca MCP 启动器，轮换三种发起来源。每轮执行和复验各一次，同一 Issue 重投复用原 Run，取消只影响目标 Run。Orca 桌面还需要独立的共享实例验收。专项测试命令：`python3 -B integrations/multica/lab.py /path/to/clean/multica-v0.16.1 --interop`。需 Postgres 17、Go 与两款 CLI，不指向已有工作区。

## 临时对照试验（可选，与已绑定实例分开）

从源码根目录用本分支的二进制启动：

```sh
make build
python3 -B examples/swarm-demo/pilot.py
```

1. 终端打印两个独立路径，保留当前进程。Orca 只用 `orca` 行后面的绝对路径作为专属 stdio MCP 的启动命令。不能填日常通用的 `swarm-mcp`。每次启动会生成新的隔离实例和路径。
2. 在 Orca 的 Bots 面板创建 `Swarm Demo`，不选业务项目；按 `examples/swarm-demo/ORCA-BOT.md` 明确行为。Orca 的 `bot create --offer` 也只能从已有 Bot 聊天发起提议，必须由所有者点击创建。
3. 在新 Bot 的 Tools 中添加上述专属命令，名称 `swarm-demo`，只授予该 Bot。核对新增工具仅有两个。临时 `pilot.py` 命令只按试验卡的「显式代号」一节核对 ID 和结果；记录真实 Bot 是否成功读取结果。外层 Bot 可能消耗模型额度，固定 Demo 动作本身不调用模型。
4. 结束时先移除本次新增的工具，再在启动终端按 Ctrl+C。临时状态和路径随实例清理；已有正式配置不变。

## 复验与下一批工作

`python3 -B examples/swarm-demo/pilot.py --check` 只测试协议，不等同于实际 Bot 端到端。`python3 -B examples/swarm-demo/test_t3.py` 的 Orca、Multica 身份由测试程序模拟。下批按 [Runtime 计划](runtime-roadmap.md)第 2、5 节执行自然语言冷启动、可信会话与单端独立验收；跨端接续另测。
