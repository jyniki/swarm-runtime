# 接入与运维

[当前协议：对话、不可变回执、侧问、工作收件箱与历史补丁](turns.md)

## 新建本机工作区

已安装 `swarmctl` 时可以只用终端。下例在同一终端中运行，`SWARM_HOME` 必须是仓库外、尚不存在的绝对目录，使用真实路径。设置 `SWARM_ADDR=127.0.0.1:0` 让系统分配端口。将 `--project` 换成已有提交的可信 Git 根目录。

```sh
export SWARM_HOME="$HOME/.local/share/swarm-studio/instances/sample"
export SWARM_ADDR=127.0.0.1:0
swarmctl studio setup --project /absolute/path/to/demo --name sample
```

先核对 `root`、`base`、`home`、`control` 和 `command`。预览只检查 Git 和参数，不写文件、不启服务，也不运行测试。只读为默认值。需要提交任务时，预览与确认两次都要附加 `--control --check go-test`（`go test -json ./...`）或 `--control --check npm-test`（`npm test`）。这些检查会在执行目标时运行项目代码，只可用于可信仓库。其他自定义检查走已有的手动初始化流程。

核对后将 `FINGERPRINT` 替换为本次预览的 `fingerprint`：

```sh
swarmctl studio setup --project /absolute/path/to/demo --name sample --confirm FINGERPRINT
```

确认摘要绑定当前预览内容，不能替代本机权限。项目基线、来源、权限、目录或监听地址变化时需要重新预览。Runtime 先占用回环端口，再独占创建目录并生成 Studio 授权，启动同一套协调器。首行 JSON 返回 `protocol`、`instance`、`fingerprint`、`address`、`binding` 和本次 `boot_id`。请保留实例和绑定以便后续核对。保持进程运行，用 Studio 选择 `$SWARM_HOME/studio.json`。新实例只登记该项目，不从其他目录发现项目，不授权远端、侧问或管理权限。只读实例不会自行升级权限。失败后如目录已产生，保留现场，不要对同一目录重复初始化。

`studio setup` 将并行任务和最终交付的 Git Worktree 放在当前实例的 `$SWARM_HOME/worktrees/`，不占用个人 Codex 工作树目录。保留整个实例目录及原始 Git 仓库；删除实例也会删除尚未合入的交付。授权文件、令牌和状态库只供本机使用，分享代码时请仅导出已核对的交付补丁。

`studio setup` 启动的服务不依赖 Studio 窗口存活。关闭 Studio 只断开观察，Runtime 继续持有同一实例、状态库和协调器。Studio 的「连接与恢复」会使用保存的实例绑定检查服务状态；不会因为重连创建新的 Run 或重复派工。

只有在服务空闲时才允许停止。Runtime 会同时核对没有活动 Worker、未记录任务、Admission probe、待决问题或未知回执，并要求所有 Run 处于 `paused`、`ready`、`cancelled`、`awaiting_review`、`blocked` 或 `choosing`。业务仍在执行、结果未核实或存在待决事项时，停止请求返回 `busy`，服务保持运行。

命令行也可以使用同一生命周期协议。在另一个终端中设置相同的 `SWARM_HOME`。`INSTANCE`、`BINDING` 来自 `setup` 的启动结果，`BOOT_ID` 取当前 `status` 的 `boot_id`；绑定包含协议、实例目录、配置、授权文件和 Runtime 可执行文件摘要。

```sh
swarmctl studio status INSTANCE BINDING
swarmctl studio stop INSTANCE BINDING BOOT_ID
swarmctl studio restore INSTANCE BINDING
```

`status`、`stop` 和 `restore` 都先检查本机绑定、Git 来源和基线。`status` 通过私有控制套接字查询：运行时返回 `running` 和 `boot_id`；绑定有效但套接字不存在或拒绝连接时返回 `{"status":"offline"}` 并以非零码退出。这只说明本机控制通道离线，不保证端口可用。其他校验失败不能当作离线。`stop` 返回 `busy` 时也以非零码退出。

`swarmctl studio providers INSTANCE BINDING` 在恢复前核对本机实例、项目和程序绑定。仅已配置模型地址的控制实例可查询，返回实例标识、绑定与两个服务地址，不需要密钥，服务停止时也可使用。查询不调用模型或启动服务。

`restore` 只恢复原实例，沿用原项目、状态库和授权，成功后会生成新的 `boot_id`，但实例、地址和绑定保持不变。旧 `boot_id` 的停止请求会被拒绝。不要重新执行 `setup`，也不要同时启动两套协调器处理同一状态库。若服务被强制终止，先用 `restore`，再从 Studio 重连；普通 `swarmctl serve` 不提供这个控制通道，不能替代 `studio restore`。关窗与关机后续跑是两个不同场景；该命令不安装系统启动项。

## 连接排查

1. **Studio 尚未连接**：默认读取 `$SWARM_HOME/studio.json`，未指定目录时读取 `~/.local/share/swarm/studio.json`。从 Finder 启动时可以直接在「连接管理」选择目标实例的文件。临时 Demo 退出后文件会被清理，重开 Demo 时请选择新目录。第一次给已登记的示例项目授权，先执行 `swarmctl studio grant sample`（只读，需要控制时首次就加 `--control`），再启动或重启对应服务。已有授权不要重复创建。不要手写令牌、使用软链或放宽权限。
2. **授权文件不匹配**：`descriptor_invalid` 表示内容或字段值无效，`descriptor_contract` 表示字段集合、协议或客户端不匹配。恢复同一实例生成的原始文件；已有项目重复授权不会覆盖原授权。若 `doctor` 拒绝旧配置，保留原目录，在空的 `SWARM_HOME` 初始化独立实例后再首次授权。`configuration` 是 Studio 本机设置错误，不能据此推断授权文件已读到或需要重建。
3. **握手被拒**：先查 401 授权是否有效，再按 409 的 `contract_mismatch` 核对协议和能力，或按 `instance_mismatch` 核对连接文件与实例。远端连接另查本机隧道。不要用管理员令牌替代 Studio 授权。
4. **准备执行真实任务**：在目标实例的环境运行 `swarmctl doctor`。它检查配置、状态、必需工具和两个原生端点及环境密钥。显式使用 LayerFS 时要求 `layerfs`，配置节点时要求 `ssh`。`swarmctl route-check` 仅以配置、状态和路由为通过条件，不能证明执行工具齐全、节点在线或模型仍有额度。两条命令都不派工、不请求模型生成。

诊断命令从标准输出读取一份 JSON，按 `ok` 和进程退出码判断结果。配置缺失为 `not_found`，文件无法读取为 `unavailable`，格式或状态不匹配为 `contract_mismatch`；以上拒绝发生在探测路由前。探测后 `route_available: false` 时按 `route_checks` 定位失败阶段；`route_available: true` 但 `doctor` 失败时检查 `checks` 中必需且不可用的工具。诊断可能含本地路径和节点配置，对外分享前请脱敏。

## 运行接口

`swarmd` 使用本机回环 HTTP，每次请求要求 `X-Swarm-Protocol: swarm/6`、`X-Swarm-Instance: <instance>` 和 `Authorization: Bearer <本机授权令牌>`，拒绝携带 Origin 的浏览器请求。令牌只保存在 SWARM_HOME，工作台通过本机可信适配器或 MCP 调用。收到不同内容的重复幂等键返回 HTTP 409。创建 Run 和发送命令的 POST 需要 `Idempotency-Key`，请求体不超过 4 MiB。示例脚本见 `integrations/smoke.py`。

|方法和路径|语义|
|---|---|
|GET /v1/health|版本、实例、能力、`adapters`、`routing_policy`、`coordinator`；管理员另见活动作业数|
|POST /v1/runs|见 `examples/request.json`。不传 tasks 自动规划|
|GET /v1/runs?source=…&ref=…|列出最近更新的至多 500 个，按绑定过滤|
|GET /v1/runs/{id}|读取运行快照及 epoch、revision、同一数据库快照的 event_cursor|
|POST /v1/runs/{id}/commands|`{"op":"pause","epoch":1,"revision":1}`。过时代次或修订被拒绝。CLI 会先读取当前版本|
|POST /v1/demo/session|仅隔离 Demo 开启。按来源、环境和会话定位；`status`、`history`、`receipt` 只读。`new`、`use` 使用独立 `event_id`，`receipt` 用原 `event_id` 核对当前绑定；查询 `use` 还需原 `run_id`。|
|GET /v1/runs/{id}/events|`after` 或 `Last-Event-ID` 指定上次序号，默认每批 256；`Accept: text/event-stream` 实时续传|
|GET /v1/runs/{id}/artifacts|结果摘要、工作目录、每次尝试、路由与补丁路径|

MCP `swarm_events` 的 `after` 使用十进制字符串，返回结构仍是数组；按最后一条 `seq` 继续读。每个 Run 独立保存最后处理成功的 `seq`，重连时 `Last-Event-ID` 优先于 URL 中的 `after`。省略游标或给 `0` 从头读取。格式错误、重复传参返回 400；不存在或属于其他 Run 的序号返回 409。此时先重新核实 Run，再从 0 读取并按 `(run_id, seq)` 去重。序号在数据库中全局分配，同一 Run 内不一定连续。

MCP 使用 stdio JSON-RPC，`swarmctl mcp` 或 `swarm-mcp`，先 initialize 后 tools/list。客户端配置见 `examples/mcp.json`，GUI PATH 不完整时使用绝对路径。工具包含 run、list、inspect、events、artifacts、message、pause、resume、cancel、select、retry、bind，均以 `swarm_` 开头。MCP 未开放任意 shell、任意路径加载、人工核销和批准。

## 受限工作台

当前 `swarm/6` 的管理端与受限端健康响应包含同一 `coordinator`，例如 `{"owner":"local","generation":1,"boot_id":"0123456789abcdef01234567"}`。`owner` 为启动标识，不是主机名；`generation` 是持久化的正整数代次。服务持锁读取身份，`boot_id` 每次启动重新生成，不用于授权。客户端比较同一实例：同标识、同代次、更换启动 ID 表示重启；更高代次和新启动 ID 表示交接。Studio 缺字段、代次回退、同代换主或升代沿用同一启动 ID 时拒绝连接。仅记录本次工作区存活期间的观测值，跨进程的单写者保障由 Runtime 提供。旧二进制即使显示相同版本字符串，缺少字段也不能接入新 Studio。见[恢复演练](dual-node.md)。

各入口独立使用，见[启动与授权](../README.md)。管理客户端和受限客户端均先核对 `GET /v1/health` 中的 `version=4.0.0-alpha.8`。缺失或不同即停止，即使协议相同也不继续访问业务。受限客户端还要校验 `protocol`、`instance`、`client`、`capabilities`、`adapters` 和 `routing_policy`，项目与版本都通过后才访问业务。Studio 仅持 `studio.json`，Multica 仅持 `multica.json`；`client_grants` 按客户端和项目唯一，绑定实际 Git 根、来源及 HEAD，每个客户端持独立描述符。可在同一实例中重复 `studio grant` 追加其他项目，只有 `--control` 项目能写，服务重启生效。不接受旧字段 `client_grant`。项目项必须包含 `id`、`base`、`control`。Studio 新建控制授权可追加 `--mode hybrid` 或 `--mode remote`，分别允许混合或限定远端 Worker，协调器位置不变。须有 Git 来源与已登记节点，服务端固定节点名、主机、程序路径和候选 remote 名，配置漂移拒绝加载。仅远端授权的项目另返回 `execution_mode`、`worker_nodes` 和 `node_access`（[按需检查](dual-node.md#studio-检查节点)），表示许可范围，不表示节点在线；提交时不允许客户端覆盖。软链重定向或 HEAD 改变后不再列出该项目；快照、SSE、交付和回执也重新校验。客户端只能读取自己发起的 Run。Orca 使用本机可信 CLI 和宿主校验，Bot 工具不接受项目路径或自报聊天身份。管理员 `api.token` 不能作为客户端令牌。

- `GET /v1/projects`、`GET /v1/runs`、`GET /v1/runs/{id}` 和 SSE 只返回授权项目。`allowed_actions` 由服务端生成，写入仍复核状态。
- `POST /v1/runs` 提交 `project`、`base`、`goal`、`acceptance` 和 `policy`。`GET /v1/receipts/{key}` 以原键查询，找不到不代表可重发。
- Studio 握手声明 `inbox`。`GET /v1/inbox?offset=0` 仅供 Studio，按当前授权、来源、项目路径、基线、origin 和 Goal 的当前 Run 筛选。`decisions`、`reviews`、`active` 分别为有有效待决、可验收、其余执行中的目标数。每个目标最多一条，多项待决取最早截止，详情重新读取快照。只读项目不计个人待办；归档、暂停和受阻状态从历史查看。列表按已存证据判断，不代表实时工作区核验。
- 收件箱与最近 500 条历史独立。每页至多 100 条 `items`，`next_offset=0` 为末页；续页用 `?offset=N&snapshot=首屏摘要`。请求不合法返回 400，授权、事项或次序变化导致快照不符返回 409。丢弃整批并从首屏重新读取，不拼接两个快照。
- 交付每个文件提供 `patch_hash`（该文件完整 Git patch 字节摘要，保留结尾换行）。Studio 首屏可含 `previous`：同一 Run 上次可验证交付的 `revision`、`epoch`、`goal_revision`、`hash` 及 `files` 路径到摘要映射。历史证据或补丁无法核对时省略；不得据此批准当前版本。对照仅筛选文件，正文仍是相对原项目基线的 Diff。
- `GET /v1/runs/{id}/delivery?revision=N&offset=0` 按 `next_offset` 续页，返回基线工作区、哈希、检查清单和 Diff。二进制和过大文本只给摘要。Studio 可提交 `decide`、`accept`、`pause`、`resume`、`message`、`cancel`。人工验收 `value` 必须是当前哈希。

## 原生 Demo

### 已有原生 Demo 会话：只读查询

`integrations/workbench.py --native status` 查当前 Run；`--native history` 同时返回该会话关联的 Run ID 列表。命令只调用 `swarmctl demo-session`，无需登录或启动工作台。先将 `SWARM_HOME` 和 `SWARM_ADDR` 指向原会话使用的、正在运行的隔离协调器，可用 `SWARMCTL` 指定 CLI 绝对路径。将示例中的占位符替换为实际标识。

```sh
python3 integrations/workbench.py t3 ACP_SESSION_ID --native history
python3 integrations/workbench.py orca CHAT_UUID --bot BOT_UUID --native status
python3 integrations/workbench.py multica PROFILE_SESSION_ID --agent AGENT_UUID --environment WORKSPACE_UUID --native status
```

|来源|精确定位信息|
|---|---|
|T3|Go ACP `session/new` 返回的 `sessionId`（24 位小写十六进制），加上 ACP 启动时的 `--environment`（默认 `local`）。T3 `threadId`、T3 数据目录和 Swarm Run ID 均不能代替 ACP 会话 ID。|
|Orca|专属入口配置的 `--native-bot` UUID 和本机实际聊天 UUID。手填代号模式是单独的命名空间，可用 `swarmctl demo-session orca local-swarm-bot 代号 status` 查询。|
|Multica|Profile 回执里的 `sessionID`（`ses_` 加 32 位小写十六进制），以及同一次指派的工作区 UUID 和 Agent UUID。Issue 标题、Issue ID 和单次任务 ID 均不能代替它。|

续读时给 `--native status` 增加 `--after 上次cursor`。只有来自同一 Run 的游标有效，切换 Run 后从 0 查起。`origin_session=true` 仅表示这个会话是 Run 的原始发起方，不代表当前操作者有审批权限。`history` 包含历史 ID，`run_id` 才是当前选择，不能用列表顺序推断。标识不可用、绑定不存在或服务离线时命令失败，不回退到标题查找、创建、绑定或派工。必须指定 `--native`，只支持查询。

复验：`python3 -B integrations/test_workbench.py bin/swarmctl`，使用独立合成协调器预置三端绑定，核对历史、游标、跨会话拒绝、未访问宿主 CLI 和查询前后 Run 快照不变。该测试不替代真实宿主联调。

## Mac / Linux 节点

首选 Mac 本机服务配合 SSH 节点。SSH 使用已验证主机密钥和非交互登录，关闭端口转发。单机只读节点不要求安装 Go：可由管理员在远端部署 `deploy/swarm-node.py`，使用 Python 3.10+，确保脚本可执行，`~/.local/share/swarm/node.json` 示例：

```json
{"projects":{"sample":"/srv/repos/sample"},"actions":{"revision":["git","rev-parse","HEAD"]},"format":"swarm/6","commander_adapter":"codex","worker_adapter":"jcode","provider_profile":"native","timeout":300}
```

Python 节点只允许显式登记的固定只读动作，不支持模型或写入。模型与写入任务需使用 Go 节点；真实推理还要求节点本机配置两个模型服务及环境密钥，SSH 非交互 PATH 包含 Jcode 和 Codex 所需的 NVM Node。Linux 主机按团队约定从获准来源直接取得项目源码，在服务器执行 `make build`；不要经本机中转二进制。配置服务时使用 `deploy/swarmd.service` 用户级模板；模板将 NVM Node `v26.15.0` 放在 `~/.local/bin` 前，以保证 Codex CLI 使用匹配的 Node。Mac 提供 `deploy/ai.swarm.runtime.plist.in`，先将 `@HOME@` 替换为用户绝对路径。模板未注册自启动。

Mac `config.json` 增量字段示例，`binary` 填远端可信绝对路径：

```json
{"nodes":{"rt_dev":{"host":"rt_dev","binary":"/opt/swarm/swarm-node.py","projects":["sample"],"slots":2}}}
```

Go 节点 `binary` 填 `swarmctl` 的绝对路径，使用自身 `config.json`。远端各自直接检出同一 SHA，配置同名项目，Git origin 规范化指纹必须一致。节点回执在 `node-jobs/<attempt>/receipt.json`，作业编号与请求指纹同时匹配才可复用。

- `local` 限协调器本机；`remote` 强制 Worker 走远端；`auto` 和 `hybrid` 优先使用空闲本机并根据在途负载选其他节点。显式 `task.node` 可指定节点，集成与验收固定在协调器。默认只在总控配置模型；`nodes.rt_dev.model_access` 显式设为 `direct` 时，节点还须独立提供密钥。见[双机配置](dual-node.md#模型接入方式)。
- 写任务默认本机。**只有明确获准的 Git 通道**才在节点配置 `candidate_push_remote: {"sample":"approved"}`，同时在协调器 `nodes.rt_dev` 配置 `candidate_fetch_remote: {"sample":"approved"}`。`approved` 指两端 Git 已存在且获准使用的 remote 名称，不是 URL。Go 节点用独立 commit-tree 和只允许新建的 `refs/swarm/candidates/<attempt>` 传递成果。协调器独立 fetch，校验 SHA、父提交、内容摘要与路径。候选引用不自动删除。实际推送前需核对仓库规则和授权，不能以此绕过提交、评审与保护分支流程。
- 有未发布前驱补丁的步骤必须回协调器继续，强制远端时明确阻塞。网络失败后先查原回执，不用新编号重放未知任务。SSH 进程断开不保证远端自动停止。常驻服务若迁至远端，先停旧派工并核对剩余任务，不能同时启动两套协调器处理同一批任务。

## 运行边界

每个 Run 当前一个 Git 仓库。协调器可并发管理多个项目；Jcode 默认使用独立进程，[共享池](capacity.md)仅用于显式容量实验。跨仓原子交付、无人值守主控容灾、平台原生双向插件不包含在本版本内。当前 `project list` 只枚举显式注册，`project discover` 列出配置根的一级目录及软链，同名异根返回诊断，不申请权限。上下文来自 Git 树、根指令、任务和证据；未接入自动 TeamAI 分享或 HiFox 外发。总控依赖本机 CLI 的认证和运行策略。使用可信代码和配置；需要恶意代码级隔离时应另配受限账户或沙箱。

服务停止前暂停并等待当前步骤交回结果。仅在空目录初始化，停服后保留完整状态，恢复须使用同版程序。不要用同一个 SQLite 文件做跨主机共享。不再使用时退出服务、撤销自行登记的自启和 MCP，先保存需保留的成果，再按 Run 处置工作区。

## 目标上下文

提交 `context` 时提供序列化 JSON 字符串 `{"text":"约束","attachments":[{"name":"示例.md","text":"内容"}]}`，编码后合计最多 16 KiB。只传选定文本，不传路径。附件名可用中文和空格，不允许路径、隐藏文件、控制字符、权限描述符或同名附件。内容随请求存入私有实例并提供给总控作为资料，受限快照不回显附件；不由服务端据此打开文件。
