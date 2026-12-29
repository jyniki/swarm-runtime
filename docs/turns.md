# swarm/6 · 对话、回执与审阅

仅支持新建空实例、同格式重启。协议、配置 `format` 和证据 `schema` 均为 `swarm/6`，安装头为 `swarm/6:native/7:4.0.0-alpha.7:artifacts/2`，SQLite `user_version=6` 且表结构精确匹配。部署脚本和所有节点也必须同版。旧数据留在原目录，不执行迁移。不要让新版服务、客户端或节点接管旧的实例。回滚时停用候选，用原程序及其原目录恢复原实例。

## 操作与记录

Studio 必须使用私有 `studio.json` 和当前实例握手，具备 `turns` 能力。项目访问由客户端类型、项目标识、真实根、来源与基线共同约束。只读授权可读本项目 Studio 目标的公共对话，无侧问正文和写权限。更换授权或撤权须重启服务；项目基线变化会直接拒绝。对话随实例保留，当前没有过期删除任务；不会将附件、内部提示或推理轨迹复制到对话表。用户主动提交的正文会保存，不要在正文内填写凭据。

`GET /v1/runs/{id}/turns?after=0&through=0` 返回 `items`、`through`、`next_after`。首次冻结可见水位，后页使用本次 `through` 及上页 `next_after`，每页最多 100 条，`next_after=0` 表示读完。增量读取时将上次完整水位作为 `after`，重新传 `through=0`。序号单调但有空洞，与 SSE 独立；其他 Run、私有消息或超出范围的游标拒绝。事件与对话分别去重。每个 Run 独立读取，不跨 Run 拼接同名项目或目标。

`POST /v1/runs`、`POST /v1/runs/{id}/commands` 和 `GET /v1/receipts/{key}` 在 Studio 的**当前快照**上附加 `receipt`；普通快照没有。写入与事件、会话绑定、回执、可见消息同一事务。命令原键可重查，同键异请求冲突。`message` 的版本和交付哈希取自变更前；回执的 `applied_revision` 是该次修改生效后的目标版本。计划版本由引擎后续重规划时递增。例（只列相关字段）：

```json
{"goal":{"id":"g","revision":3},"receipt":{"operation_id":"change-a","run_id":"r","goal_id":"g","applied_revision":2,"revision":1,"epoch":2,"status":"applied","turn_id":"t"}}
```

这表示 A 提交生效于 v2，之后 B 改到 v3；绝不能把 v3 归到 A。管理 CLI `swarmctl receipt KEY` 只取管理端自己的原回执，`swarmctl turns ID [after [through]]` 查对话；管理权限可读实例全部记录。Studio 不读取管理令牌。查询和切换视图不派工。

## 侧问

在首次授权时显式执行 `swarmctl studio grant sample --control --questions`。已有授权不自动扩权。没有 `ask` 动作、合成实例、只读授权、失效项目、绑定无效、未知结果或请求额度不足均不执行。固定 Codex 总控路由，发起前复查两个 Agent 绑定与原策略指纹，单次无工具 Responses 请求，禁止续轮和回退。只传问题及有限目标状态、任务与已验证检查投影；不会创建 Run、Attempt、执行指令或审批。每个 Goal 不设追问总次数上限，同时只允许 1 问，每问不超过 60 秒及剩余期限。每问登记一次请求，设置请求上限时另给执行主线保留一次；不因中断或取消退还。当前 Run 已因明确的服务商额度耗尽而阻塞，或上一问结果未知时，不再发起新追问。实际出口和服务模型按可得回执核验，未知不推断。当前契约没有金额预算字段。

总控或 Worker 收到明确的额度耗尽信号时，同一 Run 立即停止接收新追问，无需等待执行器退出。快照不再提供 `ask`，新请求返回 409；仍在等待登记许可的请求回滚，不写入对话、不占用次数。已登记的请求允许收尾，重放同键同内容只读取原回执。核销其他 Worker 的未知结果不会解除本次额度阻塞。普通限流或原因不明的 429 不作为额度耗尽证据，不影响其他 Run。

- `POST /v1/runs/{id}/questions`：`Idempotency-Key` 必须是 UUID，正文例如 `{"text":"哪个检查覆盖倒序？","epoch":1,"revision":1,"goal_revision":1}`，最多 4096 字节问题文本。问答只对原授权且仍有问答权限的 Studio 可见。
- `GET /v1/questions/{uuid}` 查原问题；`POST /v1/questions/{uuid}/cancel` 用独立新 UUID，正文 `{}`。取消只作用于该问题，不保证上游免计费。`running`、`answered`、`failed`、`cancelled`、`unknown` 分开；重启时未完成者转 `unknown`，停止后续侧问。断线仅查原 ID。回答 `parent_id` 绑定问题；出处只允许 `state`、`task:…`、`check:…`。回答不是验收证据。仅明确确认的修改走 `message`。
- 负例：旧协议 409；失去项目授权 403；过期版本、重复键异内容、不可用预算 409；缺少问答权限不提供侧问。错误不返回内部诊断、提示或凭据。

## 收件箱和审查

`inbox` 按 decision、blocked（含 paused）、review、active 分组，`blocked` 单独计数，只读也可观察。只有未过期决策与待验收计入待办。`delivery` 历史仅支持同 Run 最近一次已验证交付：传 `revision,offset,goal,base,current_hash,current_epoch,current_goal_revision,previous_hash,previous_revision,previous_epoch,previous_goal_revision`，核对两版后分页只读；不按客户端路径读盘。行意见为 `message`，`task` 绑定原交付哈希，正文为 `审查意见 · 计划 vN` 换行加 JSON 数组 `[{"path":"x.py","line":"+2","row":6,"text":"补充边界条件"}]`。按文件路径、补丁行索引和新旧行号复验。无法定位或摘要不符拒绝，不自动套到新行。

## 复验

`make acceptance` 覆盖当前格式、CLI、合成 1/2/1、隔离上游、原回执、300 条并发分页、问答取消与撤权等。要在 macOS 上连同 Studio 一起验证，请从 Runtime 仓库根目录执行，将示例路径替换为受信的 Studio 工作树绝对路径：

```sh
SWARM_TEST_STUDIO="/path/to/swarm-studio" go test -race -count=1 -v -run '^TestOriginalReceiptAfterRestart$' ./internal/engine
```

确认日志包含 `Studio reconnected over loopback and verified original receipt`。不设置 `SWARM_TEST_STUDIO` 时只测试 Runtime。测试手动推进一次重规划，重新打开 SQLite 和引擎。Swift 通过回环 API 确认操作 A 的原回执仍指向 v2，而操作 B 已使当前目标进入 v3。此测试不调用模型。服务进程重启和切换所有者由 `integrations/test_contract.py` 及 Studio `Packaging/integration.py` 分别验证。
