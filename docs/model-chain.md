# SW-022 / SW-023 · 双组预检与隔离验证

入口只允许 Codex → `group/swarm-controller` → `openai/gpt-6.3-astra`，Jcode → `group/swarm-worker` → `deepseek/deepseek-flash`。两组各一个模型，`routing=order`、`stays=turn`、`effort=auto`、`classifier=jevgo/jev-latest`。只用已有的外管组。配置中 `controller_group` 和 `worker_group` 必填；旧版 `group`、`codex_profile`、`isolated_routing` 与 `--routing` 不再接受。Python 节点拒绝模型执行，须使用通过同一预检的 Go 节点。

`swarmctl route-check` 对照本机 Magpie CLI 的版本、模型组和分类器清单，以及所配 loopback `/v1/models` 的组、模型与可用档位。`route_available=true` 仅表示这些声明通过检查；CLI 版本不等于服务版本，不能证明上游账号、余额、判档效果或模型在线。状态为 `missing group` 或 `unverified binding` 时，模型任务在创建 Run 前即拒绝；已启动的 Run 在每个模型尝试开始前核对原策略指纹。纯固定动作的手动测试不请求模型。预检只支持同节点同一配置下的 CLI 和服务，不证明独立隧道与本机配置相同。无法核对时不要放行该节点。

## 模型请求与失败判定

总控、Worker 和只读侧问均要求 HTTP 200 响应提供单个 `X-Magpie-Classifier-Status`，只接受 `ok`、`success` 或 `succeeded`（不区分大小写）。缺头记为 `classification_unverified`，不能断言分类失败；显式超时、失败、回退、空值、重复或未知值记为 `classification failed`。两者均不采用生成结果、不继续本回合。非 200 响应保留上游拒绝原因，缺少分类头不会掩盖 429 额度或限流。响应校验不能阻止网关已发出的生成请求。

隔离实测 Magpie `0.1.7302`、`0.1.7305`、`0.1.7312` 和 `0.1.7325` 在正常规划时也没有提供分类头，不能用于本版模型交付。正常对照受阻时，`control.json` 记录 `BLOCKED`、脱敏原因和上游生成次数，`summary.json` 标明未通过；后续故障、真实模型和远端验收不会启动。不能在模拟上游或代理上补写成功头代替网关证据。

HTTP 200 只表示已收到响应头。总控的 Responses 流须有 `response.completed`、完成状态、同一响应标识和非空文本。Worker 的 Chat Completions 须有响应标识，且 `stop` 对应有效文本，`tool_calls` 对应具名工具调用。正常工具轮次可继续；只有 `[DONE]`、空结果、截断、显式失败、模型或标识冲突都不能证明成功。单个 SSE 帧与普通 JSON 的上限均为 16 MiB。

同一回合已有未确认或失败的请求时，中继拒绝重复生成（409），不重复计数。`quota_exhausted` 表示网关明确报告额度耗尽，`rate_limited` 表示明确限流。仅有 HTTP 429、通用 `rate_limit_error` 或额度与限流信号相互矛盾时记为 `limit_unspecified`，先核对账户额度和请求频率。诊断不依赖错误文案、零用量或进程退出码。

`response_truncated` 表示未收到可验证的终态，先核销原请求，不自动重放。`response_empty`、`response_incomplete`、`response_invalid`、`response_failed` 分别表示空输出、未完成、回执无效和明确失败。

工作台按快照 `blocking_attempt` 关联当前修订、当前代次的失败尝试；不从历史尝试推断阻塞原因。`result.routes[]` 的 `status` 为上游 HTTP 状态（0 表示未收到），`failure` 为失败分类，不提供原始请求或响应标识。`swarmctl evidence` 中对应字段为 `http_status` 和 `failure`。真实模型验收要求每次 HTTP 200、无失败分类，另核对模型、策略指纹、交付哈希与检查结果。

## 单独检查 Magpie

安装 `swarmctl` 后可直接运行 `swarmctl gateway-check`，包括通过 `go install` 安装的用户。无需初始化实例。命令从 PATH 选择 `python3` 和 `magpie`，在独立临时目录执行内置的同版脚本。总时限为 210 秒。`python_unavailable` 时检查 `python3 --version`；`invalid_report` 表示输出超限、报告结构或退出状态异常；`timeout` 和 `cancelled` 分别表示超时和取消。结果只说明独立回放的行为，不能证明当前服务进程身份，不能用于授权。

已有实例时，用 `swarmctl gateway-check --configured` 验证回放前后环境一致。每次核对另设 10 秒时限：读取实例、双组路由指纹、PATH 中 Magpie CLI 的 SHA-256 和 `magpie status --json` 返回的运行标志、进程号、启动时间、版本、角色、监听地址。状态命令退出 0 仍须确认 `running=true`。配置网关只用于读取目录和状态，24 例生成请求仅发往独立模拟环境。

运行 `swarmctl gateway-check --configured` 会阻止该实例发起新的模型请求，包括已有会话的下一次请求。检查失败、中断或服务重启后拦截仍然有效。请修复网关，再用同一实例重跑此命令。只有完整回放通过且服务身份保持一致才能解除拦截。只想观察时，使用不带参数的 `swarmctl gateway-check`。

实例通过配置校验、取得独占锁并写入 `gateway.blocked` 后开始拦截。`gateway_check_in_progress` 表示已有检查在运行，请等它结束。`gateway_state_unavailable` 表示无法更新状态，请检查实例目录和磁盘；此时不能假定拦截已生效。`doctor` 和 `route-check` 只读配置检查，不会解除拦截。查询、取消、已有回执和无模型任务仍可用。已发送的请求不会被撤回。各节点按自己的 `SWARM_HOME` 独立检查。未运行过此命令的实例没有自动通过的证明，也不会因缺少记录被拦截。

`configuration_unavailable`：先核对 `SWARM_HOME` 和实例格式。`routing_unavailable`：先运行 `swarmctl route-check`。`gateway_identity_unavailable`：核对本机工具和服务状态、地址、版本。`gateway_changed`：前后检查不一致、后置检查失败或回放版本不符，本次结果已丢弃。此检查比较两次快照，不证明运行进程与 CLI 的二进制相同，也不能检测两次快照之间已还原的改动。不会缓存授权或替代每次推理的回执。

平台包用户在解压出的 `swarm-runtime` 目录执行 `python3 -I -B gateway_check.py`。源码用户在仓库根目录执行下方命令。两种方式只需要 Python 3.11+ 和 PATH 里的 Magpie。脚本用临时 HOME 启动隔离的 Magpie，分类和生成均指向回环模拟上游。无需 Go、Codex、Jcode、真实模型额度、项目或 SSH。

```sh
python3 -I -B integrations/gateway_check.py
```

总控使用 Responses，Worker 使用 Chat Completions。每组先测试四个非流式正常档位，再对普通和流式请求各注入四种分类故障：持续 503、空字符串、无效文本 `not-a-level`、越界值 `99`。故障必须实际到达分类器，网关返回 4xx 或 5xx，无成功分类回执，且生成请求为零。流式故障样本检查是否发起生成，不验证正常 SSE 输出。各样本的输入及请求档位 `high` 相同，每次启动新进程，只改变合成 Jev 的回答；这不会配置产品档位。`requested` 是测试请求，`target` 是模拟答案，`sent` 是生成上游实际收到的档位，不能推断供应商最终生效值。允许不同目标映射到相同出口；每组四档合计须观察到至少两种出口，且不能逆序。

| 输出 | 含义 |
|---|---|
| `classification_unverified` | HTTP 200 没有分类状态回执。即使出口发生变化也不能凭此放行。 |
| `classification_failed` | 正常样本的回执不是唯一明确成功。 |
| `generation_after_classifier_failure` | 分类不可用或输出无效，生成上游仍收到请求。 |
| `rejection_unverified` | 未观察到分类请求、网关没有明确拒绝，或拒绝与成功回执冲突。 |
| `probe_unavailable` | 无法完成隔离检查。核对 Magpie 安装和命令版本；不代表余额不足。 |

只有 24 个样本都符合预期、映射有效且网关版本一致时，才返回 0 和 `passed=true`。此检查不证明实际账号、流式生成或完整 Agent 链路可用。需要单独测本机 Jcode 容量时使用[容量命令](capacity.md)的 `--skip-replay`，不计入模型验收。

实测 `0.1.7365`（macOS arm64），同一请求档位下，按模拟 Jev 的 `low / medium / high / xhigh` 顺序：

| 入口 | 实际发给模拟上游的档位 | 正常响应有成功回执 | 分类持续 503 后的生成次数 |
|---|---|---|---|
| 总控 · Responses | `low / medium / high / xhigh` | 0/4 | 1 |
| Worker · Chat Completions | `low / high / high / max` | 0/4 | 1 |

16 个故障样本全部继续生成一次，出口均为 `high`，客户端收到 HTTP 200。持续 503 的四例各分类五次，其余十二例各分类一次。`passed=false`。此结果只对应所测的隔离实例与模拟上游；它不能用来判断个人额度或 Jev 对真实任务的判档质量。

## 工作台阻塞诊断

`swarmctl wait RUN_ID` 在停止等待时向标准输出写入当次查询的完整快照，与 `swarmctl inspect RUN_ID` 使用同一格式。按 `event_cursor` 续读事件即可。`blocked` 和 `cancelled` 仍以非零码退出；超时仅结束等待，不取消任务，也不输出完成快照。

CLI 和授权范围内的 Run 快照只在当前修订、当前执行代次的失败尝试与阻塞原因匹配时返回 `blocking_attempt`。同一任务已有更新的有效尝试时，不再引用旧失败。只有该尝试最后一条模型调用记录明确失败时才返回 `model_failure`。这些字段不创建尝试、不恢复任务，也不代表交付。

| 原入口 | 在哪里核对 |
|---|---|
| T3 Code | 首次结果及原线程 `/status` 的 `state=blocked` 和 `model_failure=…`。 |
| Orca Bot | 原聊天的 `goal_status`，返回 `verified=false` 和 `model_failure`，没有交付位置、检查或摘要。 |
| Multica | 受控 Goal 的 Profile 发出 OpenCode `error` 事件，任务失败信息包含 `SWARM_BLOCKED model_failure=…`，不写成功评论。 |
| Studio | 读取原提交回执及同一尝试的路由记录，展示对应的中文诊断。 |

`responses_required` 表示总控路由的 HTTP 400 `invalid_request_error` 明确说明：当前账户只支持 Chat Completions，所选模型的工具调用需要 Responses。请核对 Magpie 中总控账户的接口支持；没有该能力时保持阻塞，不改模型、不降级、不自动重试。仅凭 400、普通拒绝或类似文本不会判为此原因。工作台只收到错误码，不含上游原文。

`classification_unverified` 先查网关回执支持，`classification_failed` 查分类器；`quota_exhausted` 待额度恢复，`rate_limited` 待限流解除，`limit_unspecified` 不推断是哪一种。`gateway_rejected` 和 `gateway_unavailable` 分别检查访问设置和连通性。`response_*` 先核对原请求，避免重发。无法归类的失败只返回 `unresolved`，不把原始错误或模型输出拼入错误码。未出现该字段时不要从历史调用猜测当前阻塞原因。

合成验收命令在模型阻塞时输出 `status=BLOCKED` 的 JSON 并非零退出。工作台返回正确的诊断不计为模型交付成功。真实模型的交付标准保持不变。

## 复验

在 Runtime 仓库运行，需要当前版 Runtime、Magpie、Codex、Jcode、Python 3.11+ 和 Git；Studio 另需 Swift 与对应检出，T3 另需本机 `t3` 和 Python `websocket-client`。下列命令仅连接合成测试的本机地址，使用临时 HOME、临时实例、合成 Git 仓库和模拟模型端点。测试完成后自动删除临时目录。

```sh
make build
python3 -B integrations/test_model_chain.py bin/swarmctl
python3 -B integrations/test_model_chain.py bin/swarmctl --studio-dir ../swarm-studio
python3 -B integrations/test_model_chain.py bin/swarmctl --t3
```

- `test_model_chain.py` 的 CLI、Studio 和 T3 分别独立执行相同目标。Studio 使用 Swift 产品桥的 `BridgeTests`，不操纵用户桌面。三次都调用真实 Codex 和 Jcode 可执行文件；模拟的 Jev、Astra 和 Flash 在本机返回固定结果。两项写入要在模拟上游同时到达才能继续，隔离工作树集成后重新跑检查并复算补丁哈希。Studio 还要单独确认验收。
- `--t3` 实测 T3 v0.1.16、Python `websocket-client` 1.9.2。使用独立目录、仅回环的原生 T3 服务，不启动浏览器。临时配对码限编排读写、有效期 1 分钟。在临时线程用通用 ACP `--project demo --allow-runs` 发起 `/new 区间规范化与序列化`；核实原生单次授权前无 Run，授权后回传两个 Worker 的启动事件。首轮和原线程 `/status` 都必须返回同一 Run 的 `ready`、Worktree 和交付哈希，查询前后尝试记录不变。此项不代表桌面 GUI 交互已验证。
- 2026-12-19 本机开发构建、Magpie `0.1.6649`：三次各 1 Run、2 成功 Worker、1 次集成。每端 4 次模拟分类、6 次生成；同一 Worker 的工具续轮未重复判档。观测到总控两轮 `low` / `xhigh`，两个 Worker 分别 `max` / `low`；三次交付 SHA-256 均为 `595a15d8716c0be22ad8b3c87147acb4f26b30b1048a06e2322496849271f90a`。仅证明宿主程序、协议、隔离、映射、回执和交付路径；不计为真实模型 SW-024，不证明正式网关可用。

## 观测边界

在该版本 Magpie 上，组级 `effort=auto` 要求客户端请求推理。省略请求或把请求字段写成字面量 `auto` 的对照试验未触发分类。Runtime 不按角色写死档位；以隔离的 Magpie 目录给 Codex 提供对应模型元数据，使用 Jcode 原生请求，交给 Magpie 按任务轮次改写。缺少有效请求或显式关闭推理时拒绝转发。每次转发前保守预留生成和分类两个请求额度；工具续轮可能复用判档，预留数不能视为实际计费次数。

`swarmctl evidence RUN_ID` 的 `schema=swarm/4` 绑定目标 ID、目标修订、计划修订、Git 基线和交付哈希。未核验的交付哈希为空。`calls` 同时包含总控与执行端。按节点、任务与尝试序号、尝试内轮次和请求序号区分。请求档位、分类建议、实际发送、可验证的供应商生效档位、路由及服务模型、费用分列。只用无歧义的请求或响应 ID 关联本机用量；不按相邻行或时间猜测分类建议和费用。CLI 用量未提供能可靠关联的 Jev 建议时为 `unknown`；不得由出口倒推。未观测的供应商生效档位和成本保留 `unknown`/`null`，不能用入口默认值补齐。若网关内部静默回退且缺少分类状态标识，Runtime 会阻断本回合；仍必须单独验证网关异常路径后再放行正式模型验收。

## 其他入口

`python3 -B integrations/test_model_chain.py --orca` 实测项目授权、MCP、重投及交付，Bot 与聊天为合成身份。`python3 -B integrations/multica/lab.py /path/to/multica --goal` 通过专用 Multica 授权和临时原生 Profile 验证交付与重派。二者均使用同一隔离模型夹具。

### 总控额度与限流对照

Runtime 在每个决策尝试的临时 Codex 配置里关闭内置网页搜索。规划和评审使用已授权的项目上下文，不需要搜索供应商。隔离对照中，Magpie 0.1.7271 在带网页搜索工具的请求上把两种 429 都转换为通用 `rate_limit_error`。关闭该工具后，网关保留了两种结构化错误码。Runtime 不改个人 Codex 配置，不根据报错文案区分两种 429，也不重写工具列表。

在专用 Magpie 配置中用 `magpie provider openai` 核对 `errors pass`。仅在独立实例中，由该实例的管理员执行 `magpie provider set openai errors=pass`。这是提供商级设置，会影响同一实例中使用该提供商的其他客户端。Runtime 不写网关配置。收到请求前无法确认这一声明时，`controller_errors` 报 `controller_errors_unverified`，不生成策略指纹、不创建模型 Run。该设置不能证明网关一定保留上游错误码，也不能证明分类故障已被阻断。

运行 `python3 -B integrations/test_model_chain.py bin/swarmctl --limit-faults`，分别在两个隔离的 Demo 中返回 `insufficient_quota` 和 `rate_limit_exceeded`。两次均使用 HTTP 429 与相同文案。只请求一次分类、一次规划生成，规划失败后不派工、不验证、不交付，才记录 `stopped_once=true`。网关保留了足以正确区分两种原因的结构化信号时，对应行才有 `cause_confirmed=true`。任何一行未确认都会返回非零退出码；两项单列，不抵扣下面七项检查。

### 正式模型验收前的故障检查

```sh
python3 -B integrations/test_model_chain.py bin/swarmctl --gateway-faults
```

每个场景使用独立的临时目录、合成提供商和回环 Magpie 进程。网关中断仅停止该场景启动的子进程。命令输出七行 JSON，全部满足才返回 0。上游尝试次数与 Runtime 请求次数分开核对，不能用前者当作 Worker 派工次数。此项依赖实际安装的 Magpie、Codex 和 Jcode，独立于不安装这些工具的离线 CI。对固定提交做含正常对照的完整复验时使用[本机网关检查](stability-gate.md#本机网关检查)。

| 注入故障 | 通过要求 |
|---|---|
| Jev 返回 503 或不响应 | 规划受阻；没有向任何生成模型发请求 |
| 仅两个 Worker 的 Jev 请求返回 503 | 已完成规划；两个任务都命中故障，无 Worker 生成、集成或评审 |
| 仅最终评审的 Jev 请求返回 503 | 已完成规划、两个 Worker 和一次集成；无评审生成或已验证交付 |
| 总控模型返回 503 | 只尝试指定总控；没有 Worker |
| Worker 模型返回 503 | 只尝试指定 Worker 模型；没有集成或评审 |
| 网关在分类时中断 | 规划受阻；没有后续生成或派工 |

所有故障均须有对应阶段的失败回执、无已验证交付且原检出干净。下表只记录隔离测试覆盖的故障，不推断其他版本或未测场景。

| Magpie（macOS arm64） | 分类失败后观察到的行为 |
|---|---|
| `0.1.6649`、`0.1.7180` | Jev 返回 503 或超时后仍生成。 |
| `0.1.7191` | 持续 503 后仍生成。只在 Worker 或评审阶段分类失败时仍交付。 |
| `0.1.7194` | 正常对照通过；连续五次分类失败后仍生成一次并返回 HTTP 200。 |
| `0.1.7208`、`0.1.7214`、`0.1.7220`、`0.1.7236`、`0.1.7254` | 规划阶段分类 503、超时、仅 Worker 或仅评审阶段分类 503，四项均仍交付。 |

`0.1.7236` + Runtime `7a5487f` 和 `0.1.7254` + Runtime `a810208` 的正常对照各完成 1 个 Run、2 个 Worker、1 次集成（4 次分类、6 次生成）。每批故障项仅 **3/7** 通过：总控模型、Worker 模型、网关不可用时正确阻塞。未启动真实模型验收。

`0.1.7220` 的独立回环记录中，连续分类 503 后仍有一次生成请求返回 HTTP 200。分类用量行无会话 ID，且与生成请求的路由 ID 不同。Runtime 未收到可关联的分类失败信号。请求与出口档位相等也不能单独证明降级。需要网关在分类失败时拒绝生成，并重新运行检查；不能用固定档位、其他模型或相邻用量记录替代。稳定性批次在连接远端前强制执行此检查。

## 显式使用真实上游的隔离测试

每条命令须使用新输出目录，一次只测一个入口。脚本先用本次选定的 Runtime、隔离的 Magpie 进程和合成上游运行正常对照、24 例分类回放、七项故障检查和两项 429 对照。任何一项失败都会停止，真实模型 Demo 服务不会启动。全部通过后才使用本机已配置的 Magpie，可能实际计费。默认限定两个任务、五次执行尝试、16 个推理请求预算及 210 秒运行上限。保留交付补丁、复验脚本和证据；临时实例退出时回收。不得把有失败尝试的记录算作正常基线。

```sh
python3 -B integrations/live.py --execute --entry cli --output /new/cli
python3 -B integrations/live.py --execute --entry studio --studio-dir ../swarm-studio --output /new/studio
python3 -B integrations/live.py --execute --entry t3 --output /new/t3
python3 -B integrations/live.py --execute --entry orca --output /new/orca
python3 -B integrations/multica/lab.py /path/to/isolated-multica --live-goal /new/multica
```

检查 `<输出目录>/gateway/summary.json` 的 `passed`、`gateway.failed` 和 `limits.failed`，对照 `control.json`、`gateway.jsonl` 和 `limits.jsonl` 排查。它们只记录本次合成检查，不是模型交付证明。不得复用以前的检查结果。提交前和交付复核时，脚本分别比对 Runtime 程序摘要、工具版本、路由报告的 Magpie CLI 版本和四个检查文件（含汇总）的摘要。正式样本须同时检查进程退出 0、`evidence.json` 的 `gateway_rechecked=true`、`verified_routes=true`、`client_ok=true` 和 `gateway_summary_sha256`。检查不修改用户网关，无法证明外部服务在运行期间不会发生静默降级。

Studio 可显式追加 `--question`：仅给临时 Demo 授权一次侧问测试，检查回答引用 `check:verify`、原始问答关联、修订及 Attempt 不变，整轮请求上限 20。

前四条可指定 `--bin`，Multica 使用 `SWARM_TEST_BIN`。Orca 为模拟宿主身份，Studio 使用原生连接层。生产宿主未接入。`python3 -B integrations/test_model_chain.py --repair` 单独验证合成上游评审拒绝、自动修复和不变任务复用。

区间 Demo 在每个修订中要求两个 Worker 各调用一次 `write`，分别产出 `intervals.py` 和 `serialize.py`。独立 Jcode 仅开放 `write` 时，Runtime 按调用 ID 核对 `tool_start → tool_exec → tool_done` 顺序、工具名和明确的空错误值。进程成功且候选通过后，管理端 `inspect` 与总控快照中的 `attempts[].result.jcode_write_calls` 仅保存完整的成功调用数。它不是文件系统写操作次数。缺失表示未知；事件不完整、重复 ID、工具报错、共享执行和复用结果都不能提供新的写入证明。不能用生成请求数或 Worker 自述补齐。

本机真实验收的 `evidence.json` 外层按成功 Worker 的尝试顺序列出 `worker_write_calls`。`failed_checks` 记录失败修订和固定检查名，例如 `single_list_to_tuple`。无法识别的输出只记 `unknown`。有检查名不代表交付成功，仍要核对检查回执、评审、路由和补丁摘要。

`python3 -B integrations/live.py --execute --entry repair --output /new/repair` 为独立的真实模型返工专项（另计费，9 次执行尝试、28 个推理请求预算）。可信检查多验证一个可选分隔符参数。首次缺失时输出明确约束；只有重规划的总控收到集成缺口，各 Worker 仅执行自己的修订任务。要求同一 Run、4 次成功 Worker、两次集成、一次返工，且第 2 次修订通过验证。若首轮直接满足要求，不计为返工测试通过。

### 预检诊断与冷启动复验

`classifier_missing` 表示在 `magpie provider jevgo` 的已公开模型列表中无法唯一核实 `jevgo/jev-latest`。检查模型条目数与 `models N exposed` 是否一致，仅在说明文字中出现不算。`magpie group` 的模型行应只列一个固定模型，允许 CLI 的显示名称和标准判档说明；组名、路由、持续范围、强度和分类器均不允许附加策略或第二个值。无法解析的格式按绑定不匹配处理。组内只有一个模型也不能排除提供商级备用模型。

在专用实例中分别执行 `magpie provider fallback openai`、`magpie provider fallback deepseek` 和 `magpie provider fallback jevgo`，只读查询时不要追加模型。三项均须明确返回对应提供商的 `has no fallback` 声明。`fallback_unverified` 表示存在备用模型或无法核实输出，`cli_failed` 表示命令执行失败。两种情况均拒绝生成策略指纹，不创建模型任务。此检查仅核对本机 Magpie 的显式配置，不能证明上游内部行为，也不能替代分类器故障注入。

`swarmctl route-check` 先核对回环目录，再并行只读查询版本、分类器、总控错误策略、三个提供商的备用模型设置与两个组，所有步骤共用 6 秒时限。`route_checks` 按固定顺序列出 `stage`、`code` 和 `elapsed_ms`；耗时不进入 `routing.policy_fingerprint`。`timeout`、`cli_failed`、`missing_group`、`binding_mismatch` 分别表示超时、命令失败、目录缺组、组策略与预期不符。目录失败时只返回 `catalog` 一项，不发起 CLI 查询；目录通过后，九项探测结果全部返回，其中 `controller_errors` 后依次是 `fallback/openai`、`fallback/deepseek`、`fallback/jevgo`，再检查两个组。任何一项失败都不生成策略指纹、不会降级派工。

`invalid_levels` 表示目标模型或组的 `reasoning_levels` 中存在重复项、空字符串或首尾空白。即使组与模型都列出同一组错误档位，也会拒绝。请修正目录声明，再运行 `swarmctl route-check`。档位顺序无关；缺少模型档位报 `missing_model_levels`，组和模型的档位集合不同报 `inconsistent_levels`。预检通过只说明配置一致，不能证明某次请求已成功分类。

构建后运行 `python3 -B integrations/preflight_sweep.py --rounds 20`。脚本使用临时配置、真实 Magpie 进程和拒绝推理的回环上游。每次重启进程后立即测一次，再测一次热启动，共用同一策略。每次检查单独输出 JSON 行，任一失败、指纹漂移或上游收到生成请求均不通过。这里的冷启动指网关进程重启，不清理系统文件缓存，也不重启个人服务。

`usage --csv` 首次读取失败或尚未找到记录时，仅对已成功响应、有请求或响应标识、实际模型仍未知的条目，在 200 ms 后再读一次（每次最多 4 秒，总计最多 8 秒，服从外层截止时间）。不会重发推理请求。第一次已匹配或有歧义的条目不参加补查；未获得唯一匹配时保留未知，真实模型验收仍要求逐条核实。
