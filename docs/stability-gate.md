# 同版网关与真实模型复验

## 本机网关检查

只需本机原生 `make release-check` 的结果目录、同一干净提交和已安装的 Codex、Jcode。`REPORT` 指向仓库外的验收目录，`$REPORT/gateway` 必须未使用。此命令不需要 SSH、远端节点或真实上游账号，拒绝 `--execute`、`--host` 和 `--node-version`。

`CANDIDATE` 必须是完整的构建目录，报告放在目录外。启动前核对干净 Git 快照、原生冒烟平台、两个程序、两份 SBOM、三个归档、`local-check.json` 和 `SHA256SUMS`。文件缺失、多出、用软链代替或摘要不符时，在启动网关前停止。`summary.json` 中的 `candidate.inputs_sha256` 和 `candidate.checksums_sha256` 分别标识源码输入和本批清单；后续复核时任一变化都不能放行。这里核对本地一致性，外部下载仍须先[独立核验来源和成品](release.md#复验同一批成品)。

```sh
python3 -B integrations/stability_gate.py --series gateway --candidate "$CANDIDATE" --output "$REPORT/gateway"
```

下载的完整制品目录使用下面的命令。`CHECKSUMS` 来自可信构建记录，或从已按 GitHub 记录核验大小和 SHA-256 的 ZIP 中取得 `SHA256SUMS` 的 SHA-256。不能从待验目录自行生成。准备与发行构建相同的 Go 补丁版本、模块缓存及 [原生复验环境](release.md#复验同一批成品)。

```sh
python3 -B integrations/stability_gate.py --series gateway --candidate "$CANDIDATE" \
  --checksums-sha256 "$CHECKSUMS" --output "$REPORT/gateway"
```

跨平台或原文件缺少执行权限时必须提供该摘要。提供后即使同平台也先完整复验，随后复制本机程序到临时目录，核对副本摘要后仅给副本执行权限。`summary.json` 的 `candidate.host` 是构建平台，`gateway_host` 是实际执行平台。支持 Apple Silicon 和 Linux x86-64。下载件复验仅适用于合成网关；真实序列仍需本机原生构建。

先用临时 HOME 和回环合成上游跑正常对照，核对一个 Run、两个并行 Worker、一次集成、四轮本地判档、六次生成及补丁。两个 Worker 须分别写入 `intervals.py` 和 `serialize.py`，各一次。成功时 `control.json` 保留实际观察到的判档、出口和 `worker_overlap_ns`。该值是两次 Worker 尝试中较早的结束时间减去较晚的开始时间，按 UTC 纳秒计算，必须为正整数。它只说明任务执行窗口有重叠，不代表供应商同时处理了两次推理。

正常对照被阻塞时只保留 Run、网关、脱敏失败原因、Worker 和生成请求计数等摘要。`summary.json` 中 `gateway.failed=["control"]` 表示未进入故障检查，此时不再运行后续检查。

正常对照通过后，用同版网关执行 [13 例独立回放](model-chain.md#正式模型验收前的故障检查)。`replay.json` 记录两个 Agent 的出口映射、额度耗尽、限流及原因不明的 429。`summary.json` 的 `replay` 记录完成数、失败原因和文件摘要；失败时 `gateway.failed=["replay"]`，不再运行故障链或真实服务。回放仅在临时 Demo 中创建 Run。

接着执行[五项故障检查](model-chain.md#正式模型验收前的故障检查)，将每个独立 Run 的结果写入 `gateway.jsonl`。最后执行[额度耗尽和限流对照](model-chain.md#总控额度与限流对照)，写入 `limits.jsonl`。八个 Run 必须互不重复，使用同一版本的网关。`summary.json` 分别在 `gateway`、`limits` 下记录两组检查的完成数、失败项及文件摘要，`gateway.passed` 表示整个网关检查通过。`request_limit=0` 指无真实模型样本，合成上游仍会收到请求。异常时查看 `active` 指向的步骤，已写入的行保留。核对每条失败回执与实际生成计数，不从故障注入次数推断派工次数。

两种 429 都必须在唯一一次规划请求后停止，且结构化回执与注入的错误相符。`limits.failed` 中的 `stop` 表示未证实只请求一次且停止，`cause` 表示已停止但无法准确区分原因，`identity` 表示原生路由版本或 Run 身份不匹配。原五项故障与这两项独立计数，任一失败都不能进入真实验收。

只有进程退出 0 且 `passed=true` 才算本机工具与合成上游通过。配置预检不能证明这一点；此检查也不能证明生产模型服务或远端服务的实际行为。

[单端真实模型验收](model-chain.md#显式使用真实上游的隔离测试)复用上述正常对照与故障判定，输出在该次验收的 `gateway/` 子目录。单端检查绑定指定的本机程序；它不验证跨平台构建，不代替固定提交的双机批次。

## 单次远端验收

真实模型测试统一从 `stability_gate.py` 启动。只有在隔离节点已经安装同版 Runtime，且有真实模型调用授权时，才从以下命令中选择一条。每条命令都要指定本机干净提交的发布检查目录 `CANDIDATE` 和全新输出目录。首次 SSH 前会自动重新执行正常对照、13 例路由回放、五项故障检查及两项 429 对照。不读取上次的通过结论。

```sh
python3 -B integrations/stability_gate.py --execute --host rt_dev --candidate "$CANDIDATE" --series hybrid-once --output "$REPORT/cli"
python3 -B integrations/stability_gate.py --execute --host rt_dev --candidate "$CANDIDATE" --series hybrid-once --studio-dir ../swarm-studio --output "$REPORT/studio"
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series offline-once --offline-seconds 120 --output "$REPORT/disconnect"
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series restart-once --offline-seconds 120 --output "$REPORT/restart"
```

| 模式 | 通过条件 |
| --- | --- |
| `hybrid-once` | 先在 macOS arm64 发起无推理 Git 交付、回执恢复与错误基线检查；再由 CLI 或 Studio 桥单独提交，1 个本地、1 个远端 Worker，1 次集成。 |
| `offline-once` | 54（默认）、120 或 300 秒内两名 Worker 启动并完成交付，首次重连即 `ready`。 |
| `restart-once` | 54（默认）或 120 秒，L2 等待集成时重启临时协调器，核对原尝试、决策和请求，再批准集成。要求 `delivered_offline=false`。 |

所有远端批次均可按[双机说明](dual-node.md#每台机器独立选择官方变量)追加 `--controller-key-env NAME` 和 `--worker-key-env NAME`。`key_sources` 只记录显式选择的变量名；空对象表示两个默认通道。预检、固定动作、执行、重启和证据核对使用相同的名称，来源不匹配即停止。值由各执行环境独立提供，不传输、不写入报告，也不参与策略指纹。纯本地合成 `gateway` 不接受这两个参数。

单次验收限一个真实模型 Run，最多 16 次请求；不计入下方完整批次。`summary.json` 记录 `series`、入口、窗口、请求上限和本批文件摘要。每个样本前后核对程序、工具版本、网关记录、预检及已有样本，发生漂移时停止。仅在退出码为 0 且 `passed=true` 时计入相应模式。使用 [dual_node.py 与 managed_live.py](dual-node.md) 单独执行固定动作或无推理预检无需运行合成模型链。这两个命令不接受真实执行参数。

## 双机批次

只对已授权、独立的 Demo 节点运行。离线测试 `make acceptance` 不连服务器或调用模型。以下两组命令需要真实推理、临时用户服务及已安装的同版 Linux 候选；不能用于正式项目。`CANDIDATE` 是 `make release-check` 的结果目录，源码须为对应的干净提交。先按 [双机说明](dual-node.md) 完成 Linux 原生执行、CLI 对照和无生成预检。两组串行执行；每组输出到全新目录。

```sh
python3 -B integrations/stability_gate.py --execute --host rt_dev --candidate "$CANDIDATE" --series hybrid --output "$REPORT/hybrid"
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series offline --output "$REPORT/offline"
```

两个批次均在首次 SSH 之前重新执行上述本机网关检查，不复用独立报告。`hybrid` 的发起端要求 macOS arm64；`offline` 也可从 Linux amd64 原生构建发起。未全部通过时退出非零，不发起远端预检或真实推理。

本机检查通过后才执行远端无生成预检。混合批次的 `fixed.json` 锁定两端程序、工具、基线、接入方式和总控模型策略，默认只在总控配置密钥。追加 `--model-access direct` 时还需核验节点独立配置。远端托管批次使用 `preflight.json` 单独核验远端总控和 Node 版本。每份真实样本须包含五次不同且成功的执行尝试、两名 Worker 各一次写调用、按尝试从 1 连续编号的请求回执。逐条比对角色、实际执行节点、策略指纹、路由模型和服务模型。远端单机报告中的 `local` 指远端总控所在节点。

- `hybrid` 先验固定动作、错误基线和丢回执，再运行 10 个独立的 CLI 实例。每次只能有一个 Run、两个并行完成的 Worker、一次集成、一个远端回执，逐次核对规划、两名 Worker 与评审的模型、节点、策略、测试、原检出及候选清理。
- `offline` 依次运行 3 次 120 秒、3 次 300 秒的断开窗口，分别验证首次重连、游标、同一实例、钟差和原键去重。无需关机或等待 24 小时。
- 每次任务上限 210 秒、16 次请求；批次最多 160 / 96 次。费用仅供观测，缺失不影响放行。上游额度耗尽、证据格式或交付哈希不符、同一 Run 重复、验收失败、工具或候选漂移均停止；失败后查 `summary.json` 的 `active` 和对应样本，缺少回执先核销，禁止盲重投。只有进程返回 0 且完整 `summary.json` 中 `passed=true` 才算该组通过。失败目录不能复用，不能拼接多个批次。
