# Jcode 并行容量 · 独立进程与共享池

## ModelKit 容量对照 · 2026-12-29

历史本机构建 `dc144b2`（macOS arm64，Jcode 1.11.7，LayerFS 2.0.0），早于客户端握手修复。手工计划、真实 Jcode 和工作区，每任务两次回环请求，每次延迟 120 ms。没有 Codex 规划或真实模型。下表为每档三轮的中位数，P95 先按轮计算。共享池每 Run 最多四槽，8 任务含排队时间。

|模式|任务数|Git / LayerFS 任务/秒|Git / LayerFS 任务 P95（秒）|
|---|---:|---:|---:|
|独立|2|1.807 / 1.365|0.700 / 0.972|
|独立|4|3.627 / 2.748|0.747 / 1.005|
|独立|8|5.413 / 3.665|0.982 / 1.521|
|独立|16|7.090 / 4.861|1.799 / 2.626|
|共享|2|1.816 / 1.376|0.778 / 0.908|
|共享|4|3.617 / 2.739|0.865 / 1.086|
|共享|8|4.377 / 4.371|1.240 / 1.538|

42 个 Run、264 个任务全部验证通过，528 次模拟请求。回收 21 个专属守护进程，无遗留测试挂载或守护进程。另做四轮投影，Git 与 LayerFS 的交付哈希均一致。独立进程在 16 任务下的吞吐高于 8 任务，但尾延迟增加；这些小文件样本不足以支持调高默认并行度或切换默认工作区。

```sh
python3 -B integrations/benchmark.py --bin bin/swarmctl --skip-replay --modes independent --workspaces git layerfs --sizes 2 4 8 16 --rounds 3 --stop-on-plateau
python3 -B integrations/benchmark.py --bin bin/swarmctl --skip-replay --modes shared --workspaces git layerfs --sizes 2 4 8 --rounds 3 --stop-on-plateau
```

## 独立进程复验 · 2026-12-28

macOS arm64，历史 Runtime [`dc355b3`](release-evidence.md)（容量基线，不作为当前候选放行依据），Git Worktree 是默认选项，LayerFS 可选。用真实 Jcode 和本机回环服务，按手工计划每任务写一个小文件。每档三轮，每轮先 Git 后 LayerFS。下表取三轮中位数，P95 先在每轮计算，子进程峰值 RSS 不包含已脱离进程树的守护进程。

|任务数|Git 任务/秒|LayerFS 任务/秒|Git / LayerFS 任务 P95（秒）|Git / LayerFS 子进程峰值 RSS（MiB）|
|---:|---:|---:|---:|---:|
|2|1.817|1.815|0.649 / 0.862|104.4 / 104.2|
|4|3.616|2.746|0.748 / 0.993|211.0 / 215.8|
|8|5.405|4.368|0.987 / 1.335|450.7 / 325.3|

18 个 Run、84 个任务、168 次模拟请求。逐任务核对会话、文件归属及 LayerFS 检查点，原检出干净。测试结束后回收 9 个专属守护进程，无遗留测试挂载。本批未测共享池或真实模型。8 任务时 LayerFS 的子进程峰值 RSS 较低，但吞吐也较低；不同批次的结果不足以支持统一切换默认引擎。

```sh
python3 -B integrations/benchmark.py --bin bin/swarmctl --skip-replay --modes independent --workspaces git layerfs --sizes 2 4 8 --rounds 3
```

## 历史对照 · 2026-12-25

2026-12-25，macOS arm64，Runtime `a5fbabb`、Jcode `1.11.7`。保留 Git Worktree 和独立进程为默认值。8 任务的小文件样本中，LayerFS 中位吞吐高约 13%，但 P95 略高，目录增量峰值也更大。[12 MiB 依赖树对照](layerfs.md)中 Git 用时更短。两种负载不支持统一切换默认值。

```sh
python3 -B integrations/benchmark.py --bin bin/swarmctl --skip-replay --modes independent --workspaces git layerfs --sizes 2 4 8 --rounds 3 --stop-on-plateau
python3 -B integrations/benchmark.py --bin bin/swarmctl --skip-replay --modes shared --workspaces git --sizes 2 4 --rounds 3 --stop-on-plateau
```

每档调度槽数等于任务数。独立模式每轮交替测试 Git 和 LayerFS；共享模式另测 Git。每个 Run 使用新建 Demo、真实 Jcode、真实文件系统及本地判档。固定手工计划，每任务写一个小文件，回环服务每次生成延迟 120 ms。没有调用真实模型或 Codex 规划。测试期间另有依赖下载，绝对吞吐受本机负载影响。

|模式|工作区|任务|合格任务/秒|任务 P95，秒|最大在途模拟请求|子进程 RSS 峰值 MiB|目录峰值 MiB|增量峰值 MiB|
|---|---|---:|---:|---:|---:|---:|---:|---:|
|独立|Git|2|1.088|1.050|2|159.9|0.86|0.59|
|独立|Git|4|1.463|1.830|4|249.4|1.37|1.14|
|独立|Git|8|2.395|2.296|5|415.4|2.28|2.02|
|独立|LayerFS|2|1.082|1.384|2|130.4|1.60|1.34|
|独立|LayerFS|4|1.547|1.915|3|222.1|2.17|1.91|
|独立|LayerFS|8|2.703|2.341|3|344.1|3.36|3.10|
|共享|Git|2|1.368|0.880|2|101.8|0.61|0.34|
|共享|Git|4|2.197|1.215|4|244.7|0.75|0.48|

- 吞吐为通过文件、会话、请求数和工作区检查的任务数除以从提交至集成结束的墙钟时间，取三轮中位数。P95 是每轮任务耗时的最近秩 P95 再取三轮中位数；单轮样本少，本表各档 P95 都等于单轮最慢任务。其余列为三轮最大观测值。8 个任务并不等于 8 个同时在途的推理请求。
- 每次间隔约 150 ms 采样并加上采样本身耗时。子进程 RSS 为 Runtime 的子孙进程之和，不含 Runtime、外部测试程序、已脱离进程树的守护进程。目录按 `st_blocks × 512` 统计临时根目录下分配量，按设备和 inode 去重，不跟随软链、不遍历 LayerFS 挂载投影；包括 Git、运行数据、临时 Jcode 状态及 LayerFS 后端。另取提交前和运行结束时的目录量，增量以提交前为基线。采样可能漏过瞬时峰值，不能用于推断 APFS 物理独占空间。
- `--stop-on-plateau` 要求从 2 起逐档翻倍，每档至少三轮，对每个工作区和执行模式分别比较中位吞吐，不再增加就跳过后续档。失败整批中止。每轮标准输出 JSON 中，`round` 标识原始观测行，`median_tasks_per_s` 标识升档判定行。本次三组均未触发平台期。
- 24 个独立 Run，102 个任务，204 次模拟请求。全部通过任务标记、会话、输出文件归属、工作区类型、原检出和清理检查。9 轮 LayerFS 各验证了任务检查点，夹具共回收 9 个专属守护进程，清理后未留下挂载或守护进程。
- 共享池只验证了 2、4 路 Git 小文件样本，未复现历史内部错误，也不能推断长期稳定性。本批未放行共享池 4 路以上、独立 16 / 32 路、真实模型容量或跨机提档。
