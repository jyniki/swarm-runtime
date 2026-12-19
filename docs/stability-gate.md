# 同版真实模型复验

只对已授权、独立的 Demo 节点运行。离线测试 `make acceptance` 不连服务器或调用模型。以下两组命令需要真实推理、临时用户服务及已安装的同版 Linux 候选；不能用于正式项目。`CANDIDATE` 是 `make release-check` 的结果目录，源码须为对应的干净提交。先按 [双机说明](dual-node.md) 完成 Linux 原生执行、CLI 对照和无生成预检。两组串行执行；每组输出到全新目录。

```sh
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series hybrid --output "$REPORT/hybrid" --stop-usd 3
python3 -B integrations/stability_gate.py --execute --host rt_dev --node-version v26.15.0 --candidate "$CANDIDATE" --series offline --output "$REPORT/offline" --stop-usd 2
```

- `hybrid` 先验固定动作、错误基线和丢回执，再用 `--normal-only` 运行 10 个独立的 CLI 实例。每次只能有一个 Run、两个并行完成的 Worker、一次集成、一个远端回执，逐次核对规划、两名 Worker 与评审的模型、节点、策略、测试、原检出及候选清理。
- `offline` 依次运行 3 次 120 秒、3 次 300 秒的断开窗口，分别验证首次重连、游标、同一实例、钟差和原键去重。另做 24 小时合成常驻验证；加速演练不能替代实测。
- 每次任务上限 210 秒、16 次请求；批次最多 160 / 96 次。金额是已报告用量的逐轮停止线，不是预付硬限额。费用缺失、同一 Run 重复、验收失败、工具或候选漂移均停止；失败后查 `summary.json` 的 `active` 和对应样本，缺少回执先核销，禁止盲重投。只有进程返回 0 且完整 `summary.json` 中 `passed=true` 才算该组通过。失败目录不能复用，不能拼接多个批次。
