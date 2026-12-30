# 双机 Git 交付、回执核销与客户端离线演练

## SW-012 / 013 / 022 · Go 节点

仅在已授权测试节点运行，使用两端自建的临时 Demo。需要 Git、Python 3.10+、已验证主机密钥的非交互 SSH、两端同版 Go Runtime；远端预装 `~/.local/bin/swarmctl` 或 `~/.local/opt/swarm/<commit>/swarmctl`，按获批安装记录提供其 SHA-256。脚本不安装包、不传凭据、不读写业务项目、不注册常驻服务。默认 CI 不调用这些双机脚本。

```sh
make build
python3 -B integrations/dual_node.py --host rt_dev --peer-sha256 "$PEER_SHA256"
python3 -B integrations/dual_node.py --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256" --git --models
```

- 使用 `--release` 时只接受指定安装目录，拒绝软链和摘要漂移，不回退默认入口。Linux 初始化、探测、执行及读取回执分别打开程序、校验 SHA-256 并从同一文件描述符执行。未指定版本时仍须校验默认安装的摘要；两条示例按对应二进制分别取值。
- 默认只跑固定只读动作。两端独立生成相同 Git 基线，核验来源、完整 SHA、版本和挑战。错来源与未知 SHA 在执行前拒绝。`swarmctl nodes check NODE PROJECT [--base SHA] [--models] [--write]` 可独立预检。`--models` 核对接入方式和通道，不发生成请求。
- `--git` 在此次 Linux 临时目录创建专用裸仓库。远端 Worker 仅创建 `refs/swarm/candidates/<attempt>`，本机经 SSH Git 取回，检查提交、唯一父提交、补丁摘要、文件清单及范围，再集成到 Worktree。只清理本次 Demo 的引用并校验旧值；真实通道不自动清理。新代码拒绝多个推送地址和执行期间目的地漂移，不随推标签。两端都更新后才能将发送侧限制计入跨机验收。
- 固定故障样本在远端写完回执后断开专属 SSH 子进程。Run 阻塞、原尝试状态未知；同键重投不新增 Run，禁止直接重试，`recover` 用原尝试取回结果。固定动作日志、回执数、临时 Worktree 和双方清理独立核对。
- 真实模型改用[单次远端验收](stability-gate.md#单次远端验收)的 `hybrid-once`，会产生模型调用。该模式可追加 `--studio-dir /absolute/path/to/swarm-studio`，由独立 Swift 原生桥提交唯一的模型任务。每个入口要求 1 Run、2 个执行时间重叠的成功 Worker、1 次集成，独立重放验证并核验原检出干净。Studio 桥不等于窗口实操。

### Studio 检查节点

`GET /v1/projects` 只列授权。`execution_mode=hybrid|remote` 的 Studio 项目同时返回 `worker_nodes`（远端名）和 `node_access`（逐节点的 `coordinator|direct`）。`hybrid` 还允许在总控所在主机执行。列表、恢复连接和切视图均不主动探测。

在「节点与模型」单击「检查节点」才会发起 `GET /v1/projects/{project}/nodes/{node}?base={完整提交}`。仅限该项目具备控制权的 Studio 授权，校验来源、基线和节点策略；不能传主机或路径。总控检查本地模型配置和已配置的取回通道，经 SSH 发起挑战，核对远端仓库、执行器、模型接入方式和候选通道。检查不创建 Run、不请求生成、不推送，不能证明供应商有额度或 Git 实际可写。

响应绑定 `project`、`base`、`node`、`model_access`、`checked_at` 和配置并发 `slots`。`status=ready` 时 `worker_channel=worker/5`、`worker_adapter=jcode`，`candidate_push` 独立表示是否通过候选推送配置检查；为假时不能把写任务交给该节点。`model_unavailable`、`git_unavailable`、`unavailable` 分别提示检查模型配置、仓库与候选通道、节点连接及执行器，均不返回可用能力。检查结果不替代派工时的再次核验。

### 模型接入方式

协调器的 `nodes.<节点名>.model_access` 决定谁连接供应商。它与 `hybrid`、`remote` 这样的执行位置无关。切换方式需重新授权 Studio 混合或远端执行。两种方式都要求同版 `worker/5`，不自动回退。

| 配置 | 协调器 | Worker 节点 |
| --- | --- | --- |
| `coordinator`（省略时默认） | 保存模型服务地址与密钥来源，判断任务强度并请求绑定的 Worker 模型 | 使用 `init` 的空 `providers`，只需 Jcode、项目、Git 和同版 Runtime；预检回显协调器策略指纹，不声称本地 Provider 可用 |
| `direct`（显式选择） | 检查策略一致并逐次许可 | 自行配置对应服务和密钥，独立核验指纹并调用供应商 |

集中模式下，远端 Jcode 的模型输入（可能含代码或工具结果）经本次 SSH 连接返回协调器，响应沿同一连接返回节点。节点不能选择上游地址、请求头或其他模型。仅向可信节点派工。双机验收脚本默认使用集中模式；直连追加 `--model-access direct`。

Codex 和 Jcode CLI 是执行器，Runtime 通过隔离配置把它们接到 Swarm ModelKit；不会导入各自的登录会话或个人 Provider。模型地址、协议、模型 ID 和 API Key 必须在 Runtime 的 `config.json`/Provider 输入或服务可见的官方变量中配置。`doctor` 依据服务进程的 `PATH` 查找执行器；Codex 还需要 Node 可执行程序在该 `PATH` 中。systemd 服务若覆写 `HOME` 或 `PATH`，账号下安装的 CLI 和配置不会因此自动进入服务环境。预检应使用与目标服务相同的环境。隔离 Demo 服务的空 Provider 和精简 `PATH` 不代表账号下的真实 CLI 或 Provider 不存在，也不能作为真实模型可用的证明。

关闭 Studio 不会停止独立运行的总控。若 Mac 承担总控，离线后两种模式均不能继续获得新的推理或许可。需要 Mac 离线期间交付时，在远端独立运行总控并在那里提供模型配置，另验 `offline-once`。

### 每台机器独立选择官方变量

两端都配置 DeepSeek 官方地址与 `deepseek/` 模型时，可显式复用各自的 `DEEPSEEK_API_KEY`，无需复制为两个通道变量：

```sh
python3 -B integrations/dual_node.py --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256" --git --models \
  --controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY
python3 -B integrations/managed_live.py --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256" --node-version v26.15.0 \
  --controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY
```

参数只填变量名。也可按通道选择 `OPENAI_API_KEY`，具体绑定规则见[原生 CLI](model-chain.md#原生-cli-选择官方变量)。默认混合执行只在总控读取这些变量。显式直连时远端非交互 SSH 进程也须提供所选变量，值可不同。远端托管总控要求当地 systemd 用户服务能读取相应变量。预检不会配置用户环境。

单独测试 Go 节点时，变量名放在 `nodes` 之后、`check` 之前，例如 `swarmctl nodes --worker-key-env DEEPSEEK_API_KEY check peer demo --models`。仅直连时才需要在自定义远端入口为 `node-probe` 和 `node-worker` 提供相应选项。`node-exec` 和 `node-receipt` 不需要模型凭据。

### 任务依赖与回执恢复

本地和远端使用[同一份任务输入](goal-contract.md#worker-上下文与恢复)。远端 `Previous` 只带直接依赖的带来源文本，不传递整条历史。依赖尚未发布的写入时，自动调度只允许本地重放已核验补丁，强制远端则拒绝派工。`recover` 查询前先核对保存的任务、指令、依赖与当前尝试的输入摘要；不一致时不发送远端查询，不启动新任务。

L3/L4 用户修订时，`preserve` 可保留同一 Run 已核验的远端写入。原 Worker 的 Git 引用与提交纳入检查回执；总控按原尝试路径和摘要重放 `candidate.patch`，不再联系节点、读取远端引用或发布新提交。连续修订逐跳核对节点、任务、代次、上下文、报告、文件和补丁。补丁在规划时缺失或损坏会使该任务及依赖失效；选定后再损坏则停止回放。新集成重新检查和评审。评审拒绝后的自动重规划仍只复用本地写入。

`go test ./internal/engine -run TestRevisionReplaysReceivedCandidateAcrossRestarts` 用临时本地 bare Git 仓库、Go 节点和固定动作，撤下原候选引用后连续修订并重启总控，再修改上游验证多级失效。不覆盖真实 SSH 或模型。

`python3 -B integrations/candidate_channel.py bin/swarmctl` 使用独立仓库和 Go 节点，以本地进程替换 SSH，覆盖跨节点只读依赖、丢失回执、派发文件变化和按原尝试恢复。真实 SSH 另行验证。

### 远端模型逐次许可

Go 节点的模型预检必须确认 `worker_channel: worker/5` 和 `model_access`。模型任务使用双向 `node-worker`，固定动作使用 `node-exec`，核销仍用 `node-receipt`。自定义 SSH 包装程序必须直接转发标准输入输出，不能先读到 EOF 或暂存整个输出。

每次生成和工具续调都在原 SSH 连接上按派发摘要和递增序号申请一次许可。协调器核对当前 Run 的停止状态和显式限制，持久记录一次后才允许发送。没有固定 4 次预留。已发放的许可不因丢包而退款。断线、超时或错序不能继续申请；缺失最终回执时优先取回原尝试，禁止以新尝试代替核销。远端额度信号到达协调器之前已获准的请求可能继续完成。

协调器在每次远端模型尝试目录内原子写入 `grants.json`，记录派发摘要、累计许可次数和停止原因。集中模式另存进行中标志与路由证据摘要。收到额度耗尽信号后即使丢失最终回执、协调器重启，也不能继续派工或只凭 `confirmed-inactive` 恢复执行。用 `recover` 取回原回执；若记录缺失、损坏、仍在请求中或回执与记录冲突，结果保持未知，不接收 Git 候选。直连模式若断线先于额度信号到达，仍可从原始失败回执确认额度耗尽。固定动作不依赖该记录。

在 `coordinator` 模式下，若最终回执缺失，或已读到完整回执但 SSH 异常退出，总控可按原派发查询一次 `node-receipt`。此时至少一次模型请求已完成，所有许可均已核销，执行尚未取消或超时，且没有停止或额度耗尽信号。若已收到回执，查询结果还须与原结果一致。直连模式、固定动作、错误帧和超长帧不触发此查询。查询无结果或证据冲突时仍按未知结果处理，需显式 `recover`，不会重新派工。

接收 Git 候选时，总控在 `fetch` 前后核对同一引用。查询或拉取命令失败且执行仍有效时可补读一次；补拉前重新核对引用。若查询成功但 SHA 不符或引用消失，立即停止，不接收补丁。整个过程不重推候选，也不增加模型请求。

本机可用 `python3 -B integrations/test_worker_channel.py bin/swarmctl` 验证。需要安装 Jcode。测试使用多个独立 Go 进程、临时 Git 仓库和回环模型，以本地进程替代 SSH。覆盖两种混合方向、两个远端角色、主动设定的请求上限和正常交付。另测回执丢失、SSH 异常退出、冲突结果、超长尾帧、Git 瞬断和引用漂移。需手动核销的样本在核销前后分别重启协调器：先拒绝与许可不符的回执，再以原尝试恢复额度阻塞或 Git 交付。该结果不代表真实双机或真实模型验收。

历史记录：早期双机样本使用过不同协议和开发构建，不能作为当前产品证据。当前双机验收必须使用 `docs/release-6.md` 声明的 Runtime 版本、`swarm/6`、完整包摘要和独立 Demo；实际生效推理强度没有可绑定回执时保持未知。

同日补验：双端 `69fed1e`，指定安装路径，固定动作 Git 合成样本 `a40f55d3d5a493905499c8fa` 两个 Worker、一次集成；独立故障 `408bf961cbaf2081db2b1355` 恢复原尝试，未重复执行。错误来源、未知 SHA 均拒绝；双方清理通过。该轮仅预检模型策略。

## SW-014 · 客户端离线边界

`python3 -B integrations/remote_continuity.py --host rt_dev` 使用临时 Linux 协调器与固定动作。第一条专用 SSH 会话退出后才允许第二个依赖任务启动；断开期间由远端看门狗只读核对 `awaiting_review` 快照、事件、验收证据和暂存补丁。第二条会话逐项比对，再验证同实例、原键去重与回收。`offline_receipt.at` 必须晚于检查程序的 `verified` 标记且落在客户端离线窗口内；仅有标记不能证明交付。`--managed` 需要重连后批准集成，因此 `offline_receipt` 为 `null`。按远端单调时钟比对时间，不切断系统网络或改动电源。样本 `5085aa54312a019d6bf66100` 在客户端离开约 8 秒期间完成后续调度与验证，重连仍为原 3 次尝试。无模型请求。常驻 Demo 见下文；网络分区与跨机迁主另验。

### SW-014 · 非登录用户服务与真实模型

```sh
python3 -B integrations/managed_live.py --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256" --node-version v26.15.0
```

依赖已安装的 Linux 二进制、用户级 systemd、Python 3.10+、节点独立配置的模型端点与密钥、Jcode 和指定 NVM 版本的 Node、Codex。只发送验收脚本。清空继承环境、显式指定工具路径，在独立临时目录启动用户服务，使用回环端口。默认只验证工具版本、两个 Agent 绑定策略、服务身份与空列表，不请求生成。若具备真实调用授权，使用[单次远端验收](stability-gate.md#单次远端验收)的 `offline-once`，只提交一个自建 Demo，限制 2 项任务、5 次尝试、16 次推理请求、210 秒。远端单元有独立运行时限，不改常驻 Demo。超时或未知结果不自动重投。

如果两端 Agent 共用一个官方 DeepSeek 连接，给上面的命令追加 `--controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY`。以远端用户服务可见的 `~/.config/swarm/providers.json`（含可选 `controller_key`、`worker_key`）与变量为准。仅在登录 shell 中设置变量不能证明用户服务已获得配置。检查不复制本机密钥、不访问登录会话，也不修改服务环境。

配置或工具检查未通过时，命令输出 `check=managed-preflight`、`ready=false` 的 JSON 并以 1 退出。先确认 `cleanup=true`、`runs=0`、`generation_requests=0`，再对照以下字段处理。预检成功仅证明可启动和路由配置有效，不代表上游接受密钥或仍有额度。

| 字段 | 含义与处理 |
| --- | --- |
| `providers` | `missing` 检查远端默认文件；`invalid` 检查文件所有权、权限、六个字段以及官方变量与端点、模型前缀匹配情况；`changed` 表示启动时无法再次确认同一配置，须重新预检；`runtime_mismatch` 或 `runtime_error` 核对安装版本和本地路由检查。文件只存端点、协议和模型 ID。 |
| `key_sources`、`missing_keys`、`invalid_keys` | 仅列出选择的变量名。缺失或不合规时，核对远端用户服务的独立 API Key 来源；同一变量只报告一次。 |
| `tool_errors` | `missing` 表示未找到程序，`unavailable` 表示无法读到版本，`version_mismatch` 表示实际 Node 与指定版本不同。检查远端工具安装和 NVM 版本。 |

在 `offline-once` 中用 `--offline-seconds 54`（默认）、`120` 或 `300` 指定断线窗口。首条 SSH 会话提交并记录远端游标后退出，客户端断开期间无轮询。窗口不延长任务预算；300 秒还检查完成后的状态保留。服务看门狗为 `90 + max(210, 窗口秒数) + 90` 秒，预留首连和取证时间，systemd 硬上限再加 75 秒。仅调整该次临时服务，不改变常驻 Demo。`python3 -B integrations/test_managed_live.py` 使用合成时钟验证时限和异常，不产生真实调用。

以首会话总耗时为保守下界、指定窗口为上界，各内缩 250 毫秒，比对远端相对于提交记录的时间差，不比较两台机器的绝对时间。服务每约 100 毫秒检查墙钟与单调时钟的偏移，重连时再比对两种计时，发现超过 250 毫秒的跳变则本次无法证明离线交付。记录规划结束是否落在窗口内，要求两名 Worker 均在断线后启动、执行区间重叠，集成和评审在窗口内完成，首次重连为同一实例和 Run 的 `ready`。验证游标推进、同键重放不增加尝试或 Run、受保护测试、暂存差异摘要、原检出和清理。后续重连才完成的任务可留存最终交付证据，但不算窗口通过。

正式样本按同一构建、同一策略，120 秒和 300 秒各独立执行三次，分开记录每轮请求和证据；旧的 54 秒样本不抵扣。不要求物理关机或 24 小时等待。

2026-12-19：`69fed1e` 样本 `240b0ed2d02863300939e36d`，游标 2 → 11。断连期间两个 Jcode Worker 启动、一次集成、Codex 评审结束；首次重连已验证，未人工验收。六次请求分别归属规划、两个 Worker 和评审，两个 Agent 的出口与返回模型相符；Worker 出口分别为 high、low，分类建议与生效档位未知。该样本验证临时服务真实执行，不能替代持久服务长期运行、主机重启或分区接管验收。

### SW-014 · 真实模型在集成前恢复

给 `managed_live.py` 追加 `--restart-at-approval` 可先演练空实例重启，不调用模型。真实模型验收须获授权并改用 `stability_gate.py` 的 [restart-once](stability-gate.md#单次远端验收)，只针对脚本创建的临时 Demo。使用 54 或 120 秒窗口，300 秒会超过本次任务的审批期限。

1. 以 L2 提交一个目标。首个 SSH 客户端退出后，两名 Worker 须在断线窗口内启动且执行时间重叠。
2. 重连并确认两名 Worker 完成、唯一待决项是 `@integration`。测试进程强制终止自己启动的 Runtime 子进程，用原程序和状态目录重启。核对实例、持有者和代次不变，启动标识改变。
3. 对比重启前后的完整 Run、事件和模型证据。相同才批准该 Demo 的集成。核对原尝试、请求预留数、事件续读、单次集成、评审、补丁摘要及独立重放。重复审批和提交不能增加尝试或请求。

本项验证客户端断开后的调度和重连后的进程恢复。集成在重连后发生，`delivered_offline=false` 符合预期；该样本不能计入连续离线交付，也不能证明主机重启、服务管理器自动重启或跨机接管。

### SW-014 / 032 · 可选的 24 小时常驻观察（不阻塞发布）

仅在授权的 Linux 用户级 systemd 节点、短测达标后运行。`--start` 创建一个独立临时单元，记下其 32 位 ID。启动响应丢失时用同一 ID 查询，禁止自动重开。`--status` 只读，只有 `state=passed` 和 `cleanup=true` 才能作为完成证据。

```sh
python3 -B integrations/managed_soak.py --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256" --start
python3 -B integrations/managed_soak.py --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256" --status "$SOAK_ID"
```

固定同一已安装程序摘要，回环临时端口和独立状态。合成 L2 任务在集成审批点执行受控重启，复核同实例不同启动、决策与事件、同键重投、尝试预算 2 → 2 → 3。完成后连续观察 24 小时，每分钟核对健康、启动身份及原 Run；采样间隔超过 100 秒或墙钟与单调计时相差超过 5 秒即未通过。期末重放原审批和提交键，复核事件、交付与零模型调用。服务硬上限为 24 小时加 5 分钟；正常退出自动回收状态与工作树，仅在 `/tmp/swarm-soak-<ID>/report.json` 留摘要，应及时取证。异常中断或摘要丢失不视为成功。此项不验证主机重启、持续推理或跨机接管。

`python3 -B integrations/test_managed_soak.py bin/swarmctl` 在本机模拟一天采样、间断拒绝和短时运行，不能替代远端 24 小时记录。

### SW-014 / 020 · 系统服务异常重启与交接

```sh
python3 -B integrations/remote_continuity.py --host rt_dev --managed --release "$RELEASE" --peer-sha256 "$PEER_SHA256"
```

仅用于已获准的隔离演练，摘要取自安装记录。要求 Linux 用户级 systemd、Python 3.10+、Git 及已安装的 `swarmctl`。脚本使用随机名称的 `systemd-run --user --collect` 临时单元，独立目录与回环端口，服务只继承测试环境。仅对该临时单元主进程注入一次异常退出。退出时等待单元卸载并核对目录回收。看门狗、单元运行时限和启动次数限制用于兜底，不更改登录、开机或电源设置。

1. 第一个 SSH 客户端离开后第二个 Worker 才启动。重连找到两个已完成的 Worker 和一个仍待确认的 L2 集成决策，预算已用 2/3。
2. 验证活跃时拒绝交接。模拟总控异常退出，以用户服务的 InvocationID、进程号和重启计数确认同代重启一次。核对原 Run 快照、原决策、原事件序列和尾游标，重投原键不增加执行。
3. 停服交接至 `standby 2`，拒绝旧代，继续使用同一状态目录。演练脚本确认自己的合成审批后只集成一次。交回 `local 3`，旧代拒绝启动，重复审批不增加事件。验证文件、预算、证据和干净检出；未代为验收真实任务。

2026-12-19：`rt_dev` 预装的 `12f8c04` 通过这一流程，代次为 `1 → 1 → 2 → 3`，使用固定动作，模型请求为零。该历史样本只用 `coordinator status` 核对代次。当前脚本同时核对健康响应中的持锁身份，要求每次服务启动有不同的 `boot_id`。使用 `--release` 时锁定 `~/.local/opt/swarm/<提交>/swarmctl` 和二进制 SHA-256。`69fed1e` 的独立临时单元复验得到四个不同启动 ID，审批、预算、事件与交付核对通过。

### SW-014 · 独立常驻 Demo 与 Studio 回环连接

Linux 用户服务只运行固定合成任务，不使用真实项目或模型。先核对已安装的二进制、提交和独立授权。`RELEASE` 是安装目录名，`PEER_SHA256` 是已核对的可执行文件摘要（不是 tar 包摘要）。脚本只发送配置与初始化脚本。**仅在明确授权的新环境中执行一次 `enable`**；若已部署，直接从 `status` 开始。

```sh
python3 -B integrations/studio_service.py enable --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256"
python3 -B integrations/studio_service.py status --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256"
python3 -B integrations/studio_tunnel.py --host rt_dev --instance "$INSTANCE"
```

- `enable` 创建 `~/.local/share/swarm-studio-demo` 与 `~/.config/systemd/user/swarm-demo.service`，已有目录、单元、端口冲突或摘要错误时拒绝。保留默认命令、默认数据和登录设置。中途失败保留诊断现场，不覆盖重装。用户管理器须能在退出登录后继续运行。
- `status` 核对单元、进程路径、摘要、实例、代次、唯一项目与授权。`INSTANCE` 取已核对的 `instance`。仅监听 `127.0.0.1:8741`。服务打开时只允许以 `demo` 授权执行指定目标“区间规范化与序列化”。
- 隧道需要独立 SSH 别名，拒绝附加转发和本地命令。终端保持打开，在 Studio → 连接管理中选择输出路径的 `studio.json`。每次连接使用新的临时端口和私有文件，结束前先断开 Studio，再用 Ctrl-C 关闭。不要复制授权内容。**停用**：在目标用户下运行 `systemctl --user disable --now swarm-demo.service`，保留数据，核实 `is-active` / `is-enabled`。
- 2026-12-19 实测：Mac Swift 客户端在 L2 待决时退出，重启远端这一用户服务后，第二进程经新隧道恢复同一 Run，审批前快照一致，批准后事件 7 → 10，2 个 Worker、1 次集成、3 项独立检查通过，未人工验收。窗口只读复核交付与摘要。此样本不代表跨机迁主或真实模型无人值守。

## SW-020 / R10 · 同一实例的停机交接

新实例通过 `init` 同步建立 `coordinator.json`。缺失、无效或与实例身份不符时拒绝启动，禁止为已有实例自动补写。默认 `serve` 等价于 `serve local 1`；命令中的 owner 是同一状态目录的启动标识，不能充当跨机授权或身份认证。

1. `swarmctl coordinator status` 查询允许启动的 owner 与代次。先在当前进程暂停或完成任务并核销在途结果；授权范围内停止原用户服务，防止它自动重启。仅检查状态不停止服务。
2. 原进程已经退出、无执行中或未知尝试时，可以执行 `swarmctl coordinator transfer local 1 standby`。它只更新同一实例的启动代次，保留 SQLite、预算、命令与回执。实例已占用、旧代次重放、任务尚未排空、在途结果未知均拒绝。
3. `swarmctl serve standby 2` 重新使用原状态目录。回交也要停机并执行 `swarmctl coordinator transfer standby 2 local`，下次应显式 `swarmctl serve local 3`。旧 `serve` 不再有效，需先按实际代次同步用户服务模板。未启用常驻前不要注册模板。

这是同一文件系统和状态目录的单写者保护。不能复制状态目录到多台机器后并发启动，也不能用它证明网络分区下的仲裁。跨机接管、真实模型远端常驻、主机断电和重启续跑仍须独立部署与验收。

## 复验命令与证据

在隔离 Linux 目标节点自行获取同版代码与候选，确保来源与 SHA-256 已核对。在同版源码目录执行 `python3 -B deploy/verify_node.py /path/to/unpacked/bin/swarmctl`。仅接受本机架构匹配的 Linux ELF，输出实际二进制摘要、系统和架构；自行建立并销毁临时实例，连续验证启动抢占拒绝、离线交接 `1 → 2 → 3`、旧代次拒绝、两套 Go 实例、模拟 SSH 断连后的 Git 候选恢复。使用 `--local` 可在 macOS 演练，但输出明确标记 `linux_native=false`。此脚本不会安装或启用后台服务。
