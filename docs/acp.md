# Go ACP Provider · SW-005 / SW-006

`swarm acp` 和 `swarmctl acp` 使用同一 stdio 入口。`swarmd` 负责实际任务、权限边界和执行记录；每个 ACP 进程只管理会话、提交、进度和取消。不会自动创建或修改 T3 全局设置。

## 直接复验

从工程根目录选择一个入口。需要 Git、Go、Make 和 Python 3.11+。每次使用独立 HOME、Git 根、数据库与回环端口，退出时清理。不访问真实模型。

| 命令 | 验证范围 | 额外依赖 |
| --- | --- | --- |
| `make demo-acp` | 使用 `swarm acp --demo` 的 stdio 协议发送 `/check`，停止 Provider，再开新进程加载原会话、核对历史和 `/status` | 无 |
| `make demo-t3` | 在临时 T3 中注册本地 ACP Provider，启动线程、查询、重启 T3 后再从同一线程查询 | `t3` CLI |

成功时 JSON 输出 `provider`（`acp` 或 `t3`）、`models=synthetic`、`restored=true`、`source_clean=true`、`state=awaiting_review` 和 `counts=[1,1,1]`。这表示 100 个固定用例通过，仍待人工审查。恢复后的 Run ID 及 Worker、集成尝试均与首次一致。两个入口独立运行，无需其他工作台。也可[从发布包直接运行](release.md#试用-acp-或-t3)。

维护者可进一步运行协议回归及可选互操作专项：

```sh
make build
go test -race -run '^TestACP' -v ./internal/engine
python3 -B examples/swarm-demo/test_t3.py
```

最后一条命令额外将两个独立 MCP 来源显式绑定到 T3 的同一个 Run。Orca 和 Multica 是协议级模拟来源，未接触真实账号。可设置 `SWARM_TEST_BIN=/absolute/path/to/swarmctl` 指定待测构建。

## T3 宿主控制专项（2026-12-18）

```sh
SWARM_TEST_T3_CONTROLS=1 python3 -B examples/swarm-demo/test_t3.py
```

已在 macOS 的 T3 v0.1.13 与 Python `websocket-client` 1.9.2 下通过。T3 的 `thread` CLI 没有单独的中断和拒绝命令，专项使用同一临时服务的原生编排 WebSocket 协议 v2。仅为临时实例创建有效期 1 分钟、限编排读写的配对码，直接在内存中换取该实例的会话。T3 版本更换后需复核协议字段。脚本不操作日常工作台、浏览器或真实项目。

|操作|实际断言|
|---|---|
|运行中 `run.interrupt`|等待 Worker 进程实际启动，按 T3 的线程和运行编号中断。T3 为 `interrupted`，Swarm 为 `cancelled`，Worker PID 消失，无集成尝试，另一条已验收 Run 保持原状态。|
|拒绝权限|另设临时 `approval-required` 线程和通用 ACP 进程，目标为不会执行任务的本机监听端口。确认有待处理的 `permit-` 请求，再用 `runtime-request.respond` 拒绝。原请求记录 `resolved/decline`，线程 `cancelled`，监听端口零连接，Demo 无新增 Run。|
|审批过期（0.1.16 补验）|同一测试线程再次申请，等待超过 3 秒的试验有效期。若仍有卡片，送入迟到批准。要求线程 `cancelled`、待决归零、监听端口零连接、无新增 Run。宿主可能记录 `resolved/accept`，此记录本身不代表派工。|
|运行中关闭 T3|用文件门闩保持 Worker 运行，关闭 T3 后 Swarm 仍为 `running`。释放门闩，完成一次 Worker 与一次集成；重开 T3 后原线程可查询同一 Run 的验收结果。|
|同线程多 Run|在最初线程执行 `/new`、`/history`、`/use`、`/status`，验证历史包含本线程两个 Run，排除另两条线程，切换不重新执行。|

专项共生成 4 条合成 Run，其中 1 条中断、3 条通过检查等待验收。以上验证真实宿主的控制协议，不覆盖桌面按钮渲染、真实模型或正式工作区。

## 启动与边界

- `swarm acp --demo` 仅适用于隔离的 `demo_sessions=true` 实例，须只登记 `demo`，不配置扫描根和远端。只允许预定义的合成任务。测试服务会自动提供此环境。
- `swarm acp --project NAME --allow-runs` 是显式授权模式。仅用于受信任的本地 `swarmd`，项目必须已在同一配置显式注册，`demo_sessions` 关闭，cwd 与注册 Git 根匹配。裸 `acp` 启动失败。此模式创建 local Run，可能将上下文发送给已配置的模型，执行已配置的本地 Worker 与项目检查。新建、追加、恢复执行需要宿主回应 `session/request_permission` 中的一次性允许；缺失、拒绝、取消、超时或错误均不派工。这个授权不代替仓库审批、团队权限和系统隔离。要求逐次人工确认时应明确配置 T3 的 `approval-required`，不能假定 CLI 新建线程默认会询问。拒绝路径使用真实宿主，允许后的恢复路径使用模拟回执。
- 一次性权限的有效期为 `min(--wait, 2m)`。超时发生在提交前，迟到的允许不能授权后续目标。`TestACPExpiredApprovalCannotAuthorizeNextGoal` 覆盖首轮静默超时、第二轮收到旧批准与当前拒绝。提交后的进度等待单独计时，超时不会终止已提交的 Run。核对实际 Run 和回执，不能只看 T3 的按钮状态。
- 两种模式均可使用 `--environment local` 指定受信任的实例命名空间。使用 `--wait 15m` 设置等待上限。T3 Provider 的 `commandPath` 使用本分支构建的可执行文件绝对路径，Demo 的 `commandArgs` 为 `["acp", "--demo"]`；环境应显式提供同一协调器的 `SWARM_HOME` 和 `SWARM_ADDR`。临时实例配置见 [`integrations/acp_demo.py`](../integrations/acp_demo.py)，Provider 由 Go 程序提供。
- T3 可能在启动探测时以外部目录执行 `session/new`。这仅返回探测用模型目录，无法发起任务或读取历史。仅支持文本输入，拒绝图片、附件等未声明输入。T3 的首轮宿主包装和工具提示独立剥离；不从工具上下文扫描 Demo 命令。

## 操作语义

|动作|Demo|授权运行模式|
|---|---|---|
|首轮|`SWARM_DEMO_CHECK` 或 `/check`|普通文本建立本机 Run|
|后续|重复 `/check` 复用已有 Run|普通文本向同一 Run 追加约束，Runtime 增加计划修订|
|独立任务|`/new`|`/new GOAL`|
|查看|`SWARM_DEMO_STATUS` 或 `/status`|`/status`|
|切换|`/history`、`/attach RUN_ID`（仅空线程显式接续）、`/use RUN_ID`，只限本会话|当前只支持最近一次 Run；旧 Run 可通过授权 CLI 核对|
|暂停 / 恢复|无|`/pause`、`/resume`|
|取消|`/cancel` 或 ACP `session/cancel`|同左|
|回执丢失|`/recover` 只查询已登记的事件或会话状态|`/recover` 只读原操作回执并复核 Run、Goal、修订与代次|

`session/cancel` 仅作用于当前运行中的 `session/prompt`。停止对 `/status` 等查询的等待不会误取消后台任务。取消请求返回时可能仍为 `cancelling`，需用 `/status` 核对真正终态。关闭线程客户端或等待超时仅停止本地等待，不发送取消。不同线程并发，单线程内的重复在途请求被拒绝。已执行完成的请求若由用户再次主动提交会形成新操作；`/recover` 只用于回执未知的变更。

会话文件保存在 `SWARM_HOME/acp/` 下，绑定 `swarm/6`、实例、环境、项目名、真实目录和运行模式。单个会话用跨进程锁防止双写。文件包含消息、Run ID、事件游标和待核对请求；不得公开或提交。`session/load` 先验证本地记录，再与当前服务握手，均通过才重播消息、计划与工具进度。未标版本的记录不能导入，保留原文件，重新创建线程；若此前操作结果未知，先在原实例核实。离线期间新增的状态待下一次 `/status` 拉取。

`/recover` 不会重发创建、修订、暂停或取消。通用模式只读 `GET /v1/receipts/{key}` 和关联快照、事件。回执不存在、操作键或目标不符时保留未决状态，不能据此再次派工。Demo 中 `/new` 与 `/use` 按原 `event_id` 查询 `receipt`，不切换当前 Run；其他操作核对 `status`。

## 回执和进度续读

T3 的 `failed` 表示本轮交互失败，不能据此判断后台任务是否执行。先看同一线程的消息：

| 提示 | 操作 |
| --- | --- |
| `Operation not sent` 或 `Command not sent` | 提交前检查失败。核对连接、实例和项目后重新发起。明确的 Runtime 拒绝按返回原因处理。 |
| `Swarm receipt unconfirmed` | 操作可能已生效。不要重发，也不要另开线程重试。在原线程发送 `/recover`；重启 T3 后仍用原线程。查不到或回执不匹配时，保留原操作键，待原实例可核对后再查。 |
| `confirmed. Progress unavailable` | 已获得或找回回执。使用返回的 Run ID 和 `/status` 续查进度，无需再次 `/recover`。 |

- 通用 ACP 读取运行快照的 `event_cursor`，分页追到这个序号。快照之后产生的事件留到下一轮查询；中途读失败保留上次已保存的游标。缺失或回退的游标直接拒绝。Demo 从隔离会话的 `status` 续读。
- 尝试恢复时可能只有 `recovered` 事件。ACP 根据当前尝试状态补齐已展示工具的结束通知，重复查询不会重复通知。
- 通用 MCP 的 `swarm_events` 保持数组返回格式。第一次传 `{"id":"RUN_ID"}`；后续将上一页最后一条 `seq` 作为十进制字符串，例如 `{"id":"RUN_ID","after":"256"}`，读到空数组为止。游标必须来自同一 Run；不同 Run 的事件可以交错，不能用行数推算下一页。

## 已验证与尚未验证

已在真实隔离 T3 服务中完成上述首轮、续聊和重启验证。`TestACPCancelAndReplay` 用真实协调器和长任务验证 `session/cancel` 可以在运行中抵达，Run 进入 cancelled，重启协议会话后恢复消息，并拒绝跨环境恢复。`TestACPDisconnectOnlyDetaches` 验证断线后后台仍可交付。`TestACPDemoMultipleRuns` 验证多 Run、历史与切换。`TestACPTrustedRecoveryContract` 用模拟 HTTP 验证拒绝权限后零请求、回执丢失后拒绝新操作、恢复时复用原键。

`TestACPAndMCPDemoEventPages` 通过真实协调器验证 257 条新增事件在 ACP 和 MCP 中完整续读。`TestACPConfirmedMutationAndSnapshotBoundary` 用可控 HTTP 响应复现提交成功后首读 503、两页间出现新事件，以及恢复后补发工具终态；全程只提交一次。

隔离 T3 Web 界面已用合成上游验证一次点击批准、同线程 `/status` 与刷新恢复，交付摘要一致。首次慢审批未通过完成断言，另起样本验证成功。此界面测试不覆盖 Electron 客户端、付费模型、含多模态附件的会话、跨主机共享 ACP 历史或生产工作区。ACP 的本地目录和关联 ID 校验不提供操作系统级租户隔离。
