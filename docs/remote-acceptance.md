# Runtime 4：远端同版验收记录

本记录对应 Runtime 候选 `052ebfedfaae83683f4d93200e0b9be61586f2e4`，协议为 `swarm/4`。验收只使用自建 Demo，不使用业务项目、真实 Issue 或业务凭据。

## 构建与安装

- 节点：`rt_dev`，Linux `x86_64`
- 工具链：Go `1.27.5`、Node `v26.15.0`
- 源码：GitHub `fix/acp-current` 固定提交
- 安装：`~/.local/opt/swarm/052ebfe`
- 版本：`swarmctl 4.0.0-alpha.1`
- Linux amd64 SHA-256：`426e08edcffb4717d176915caa3999efebbd6dcd298a278e3884c417e72706e2`
- `deploy/verify_node.py`：通过

构建在 `rt_dev` 直接从 Git 完成；本机不传二进制。隔离目录不替换默认入口，也不覆盖其他版本目录。

## 稳定性门禁

| 批次 | 样本 | 结果 |
|---|---:|---|
| 混合模型 CLI | 10 个独立 Run、每个 6 次请求 | 10/10 通过 |
| 客户端断开 | 120 秒 × 3、300 秒 × 3 | 6/6 通过 |

每个样本都核对同版候选、原检出干净、双节点回执、集成交付和恢复后的幂等键。断线期间没有重复 Run、重复派工、回执漂移或协议降级。总请求数为 96；门禁不等待 24 小时，也不要求关闭 Mac。

## 复现

在 Runtime 源码树中先构建同批次成品，再在有权限的隔离节点运行：

```sh
python3 -B integrations/stability_gate.py \
  --execute --host rt_dev --node-version v26.15.0 \
  --candidate /absolute/path/to/runtime-052ebfe \
  --series hybrid --output /absolute/path/to/report/hybrid

python3 -B integrations/stability_gate.py \
  --execute --host rt_dev --node-version v26.15.0 \
  --candidate /absolute/path/to/runtime-052ebfe \
  --series offline --output /absolute/path/to/report/offline
```

`hybrid` 固定 10 个独立真实模型样本；`offline` 固定 3 个 120 秒和 3 个 300 秒断线窗口。两个批次都要求候选 SHA 与构建摘要一致，任何额度耗尽、SHA 不符、未知回执或契约漂移都应立即停止该批次。

## 仍未包含

本记录不替代正式 Orca Bot 宿主、Studio 前台辅助功能、Developer ID/公证、关机续跑、远端常驻接管或维护者合并审阅。这些是独立放行门槛，不应从本批结果推断已完成。
