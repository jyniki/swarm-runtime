# 同版真实模型复验

只对已授权、独立的 Demo 节点运行。离线测试 `make acceptance` 不连服务器或调用模型。以下两组命令需要真实推理、临时用户服务及已安装的同版 Linux 候选；不能用于正式项目。`CANDIDATE` 是 `make release-check` 的结果目录，源码须为对应的干净提交。先按 [双机说明](dual-node.md) 完成 Linux 原生执行、CLI 对照和无生成预检。两组串行执行；每组输出到全新目录。

```sh
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series hybrid --output "$REPORT/hybrid"
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series offline --output "$REPORT/offline"
```

两个批次均在首次 SSH 之前用本机原生候选、Codex、Jcode 和隔离的 Magpie 执行[五项网关故障检查](model-chain.md#正式模型验收前的故障检查)。`hybrid` 的发起端要求 macOS arm64；`offline` 也可从 Linux amd64 原生构建发起。故障检查只请求本机合成上游，不占用真实批次样本。每项独立 Run 的结果写入 `gateway.jsonl`，`summary.json` 的 `gateway` 记录完成数、失败项与完整文件摘要。中途异常保留已写入的行。未全部通过时退出非零，不发起远端预检或真实推理。不能用旧报告跳过本次检查。

本机检查通过后才执行远端无生成预检。要求两端 Magpie CLI 版本相同；版本一致不证明两个网关服务行为一致，本机故障检查不能代替远端实测。每份样本须包含五次不同且成功的执行尝试、两名 Worker 各一次写调用、按尝试从 1 连续编号的请求回执。逐条比对角色、实际执行节点、策略指纹、请求组、路由模型和服务模型。远端单机报告中的 `local` 指远端总控所在节点。

- `hybrid` 先验固定动作、错误基线和丢回执，再用 `--normal-only` 运行 10 个独立的 CLI 实例。每次只能有一个 Run、两个并行完成的 Worker、一次集成、一个远端回执，逐次核对规划、两名 Worker 与评审的模型、节点、策略、测试、原检出及候选清理。
- `offline` 依次运行 3 次 120 秒、3 次 300 秒的断开窗口，分别验证首次重连、游标、同一实例、钟差和原键去重。无需关机或等待 24 小时。
- 每次任务上限 210 秒、16 次请求；批次最多 160 / 96 次。费用仅供观测，缺失不影响放行。上游额度耗尽、证据格式或交付哈希不符、同一 Run 重复、验收失败、工具或候选漂移均停止；失败后查 `summary.json` 的 `active` 和对应样本，缺少回执先核销，禁止盲重投。只有进程返回 0 且完整 `summary.json` 中 `passed=true` 才算该组通过。失败目录不能复用，不能拼接多个批次。
