# SW-010 / SW-011：可靠性、故障演练与维护

## 复验入口

本机候选检查：`make release-check PREVIOUS=/absolute/path/to/old/swarmctl RELEASE_DIR=/new/directory`。需要已有 Go 依赖缓存、原生旧版（支持 Demo 但没有 `session_history`）与未占用的输出目录。脚本先复制构建和离线测试输入，不安装、不触碰现有 `bin/`。运行 `make acceptance`，校验改名的同版副本确实被拒绝，再用独立旧版验证升级和离线恢复，核对 SQLite、Run、绑定和尝试 ID。输出二进制、`SHA256SUMS` 和 `local-check.json`；`preflight_only=true` 仅为工作区预检。交叉编译不等于目标平台已运行。T3、Multica、真实 Jcode 和 LayerFS 专项需要单独执行。

从代码根目录执行，使用临时生成的合成 Git 仓库。测试不会读取业务仓库，不接正式 Agent，不调用付费模型。`fault_injection.py` 只对自己启动的测试协调器发送 SIGKILL。

```sh
make build
go test -race -count=1 ./...
go vet ./...
python3 -B integrations/smoke.py bin/swarmctl
python3 -B integrations/fault_injection.py bin/swarmctl
```

`.github/workflows/verify.yml` 在 Linux 和 macOS 上以只读仓库权限运行格式、依赖、静态、竞态、双目标交叉编译、离线集成和强退测试。固定 checkout、setup-go 的提交版本。工作流文件已做结构检查；实际托管 CI 结果须由目标仓库独立确认。LayerFS、真实 T3、SSH、推理与付费容量试验不在默认工作流中。

## 慢操作与重复投递

`recover` 和 `approve` 在读到一致的 Run 快照后释放协调器锁，随后做 SSH 或 Git 核验。提交前在锁内复查幂等键、事件位置、状态、代次和修订。即使人工核销未改变代次与修订，旧回执也不能覆盖它。冲突时先查 Run，再决定是否用原键重试。项目发现、解析基线与 origin 同样在锁外；同时最多 `min(parallel, 8)` 个项目解析。每次探测限时 10 秒。相同请求共享探测，等待方超时不影响发起方；不会用未知结果自动重派。

专项 `go test -race -run 'Test(SlowCheck|ConcurrentAdmission)' -v .` 用本机阻塞的 SSH/Git 替身验证其他任务可以暂停、明确取消优先于审核、人工核销优先于迟到回执、同键复用与不同请求冲突。

## 故障处理与恢复边界

- `attempt.started` 持久化后才派工。每个协调器管理的尝试有 `<SWARM_HOME>/runs/<run>/<attempt>/lease.json`，记录节点、代次、任务版本、协调器 PID、心跳和截止时间。约每 3 秒续约，15 秒失效，以尝试截止时间为上限。落盘失败时取消在途尝试、阻塞并保留待核实状态。该心跳表示本地协调器仍在管理此尝试，不证明远端进度，也不允许抢占、自动重派或判断远程进程是否停止。
- 本机协调器启动的命令型动作、主控、Jcode、SSH 客户端和检查由独立进程组监护。协调器直接被杀时，监护进程在专用管道 EOF 后结束本组进程，防止孤儿进程继续写入。正常退出或超时同样回收本组。Git 和 LayerFS 管理操作不加入业务命令监护组。此机制不覆盖主动另开会话/进程组的后代、远程执行端、已提交的外部写入或 LayerFS 内部服务；不能当作恶意代码隔离。
- Worker 完成时先保存 `receipt.json`。SQLite 入账失败时只重试对账，不重跑 Worker。重启对照原尝试 ID、任务、类型、节点、代次、修订、时间和产物，校验补丁路径、摘要和写入范围；集成或复审成功回执还会检查当前 Git 交付是否仍与已验收版本一致。缺失、损坏或不匹配归入 `unknown`，Run 进入 `blocked`。回执完整性校验是防止错误恢复，不是密码学签名或掉电持久性保证。
- 未知结果先用 `inspect`、`events` 和维护报告核实。远程先 `swarmctl recover RUN_ID ATTEMPT_ID` 按原请求查询。只有确认原进程及外部写入都已核清后，才可 `swarmctl reconcile RUN_ID ATTEMPT_ID confirmed-inactive`。此命令不重放。需要重试时由操作者另行 `swarmctl retry RUN_ID TASK_ID`。若曾请求取消，优先完成取消。

## 只读维护

```sh
swarmctl maintenance doctor
swarmctl maintenance leases --run RUN_ID
swarmctl maintenance preview --run RUN_ID
```

三者直接以 SQLite 只读模式访问本机配置对应的状态库，不需要运行 HTTP 服务，不接收其他机器的路径。`doctor` 执行 SQLite quick_check，遇到未核销尝试或异常活动租约时输出报告并非零退出。`leases` 仅呈现本地租约；`preview` 还看当前配置下运行时命名的 Worktree 和未登记的 Run 目录。读取是瞬时快照；协调器崩溃或短暂转态后可重新确认。没有删除开关。

|处置标记|后续处理|
|---|---|
|`protect-in-flight-or-unknown`、`retain-remote`|核实原运行端、进程和回执，不得按租约逾期直接清理|
|`protect-delivery`|最终交付及失败的集成现场，应保留至人工核实|
|`protect-modified`、`protect-indirect-path`、`protect-unverified-project`、`protect-foreign-worktree`|未通过干净性、归属或路径检查，不可回收|
|`review-clean-worker`|仅列出可供复核的干净本地候选。仍需独立核实挂载、引用、其他使用者和已保留产物|
|`retain-ledger`、`retain-for-inspection`|保留运行证据；当前路径下没有可判断为干净的工作区|

`logical_bytes` 是候选普通文件长度之和，不代表删除后释放的物理空间。`free_bytes` 是状态目录所在卷此刻的可用量。阈值以协调器环境变量 `SWARM_MIN_FREE_BYTES` 设置，在派工前同时检查状态目录和工作区所在卷。默认未开启；示例 `SWARM_MIN_FREE_BYTES=1073741824 swarmctl serve` 保留 1 GiB 准入下限。若空间不足，阻塞新派工；空间恢复并且没有在途执行时 `swarmctl resume RUN_ID` 重新检测。此保护并非硬配额，不限制执行过程中新增写入，也不测远端卷。

## 已验证的故障与限制

- 实际进程级注入：合成命令设置启动标记、计划 6 秒后产生延迟写入；确认心跳续租后强退服务。新服务确认未知结果、拒绝盲重试、重复提交返回原 ID、现场只读预览保护原工作区。原定写入时间过后未出现延迟标记。
- 独立测试：仅在临时 SQLite 上注入一次事件落盘失败，确保恢复的是已存回执。拒绝跨代次、节点不符、摘要破坏、范围扩张、缺少证据与验收后被修改的交付。验证在途候选评审不会被调度循环重复创建，磁盘低于阈值时可恢复而不绕过门禁。
- 本批未做远端主控迁移、真实网络分区、宿主断电、多主仲裁或生产目录回收。共享资源清理须另行确认；生产使用前需在目标节点复核。

## SW-020 手动交接与灾后恢复

运行 `python3 -B integrations/handoff_fault.py bin/swarmctl`。该脚本只在临时 PATH 中放入 Git 与两个模拟总控，不把真实账号、用户目录或商业模型二进制交给被测服务。工作流使用真实协调器、SQLite、HTTP 和 Git，显式任务图有三个带依赖的合成 Worker。每次均在 Worker 已启动且未交回结果时请求切换：

1. Codex → Claude Code → Codex，两次均成功。每次切换请求都用同一事件键重投，旧代次取消请求被 HTTP 409 拒绝。
2. 第三次切换故意让模拟 Claude Code 以状态 19 退出。Run 保持原 Commander 并暂停，未自动重试。强退并重启服务，再次提交原事件仍返回同一个暂停的 Run。
3. 显式恢复后由当前有效代次的 Codex 完成复审。三个任务各写入一次，检查脚本在干净的集成 Worktree 验证全部三个文件，主检出保持干净。

本机上述协议演练通过。未用商业模型完成真实双向故障切换，所以只证明调度、交接上下文和失败保护。自动故障转移目前应保持关闭：离线、授权终止、供应商超额、网络分区与单次执行超时均不足以证明旧主控停止。自动模式还需证明唯一协调者、跨节点写入资格、原在途操作核对、目标主控授权与预算、可复验交接记录及人工停机策略。任何条件不明，维持暂停或 `unknown`；不得在进程不明时自动启用另一主控重放。
