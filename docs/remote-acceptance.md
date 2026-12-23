# Runtime 4：远端同版验收记录

## 双机固定动作复验（`7a5487f`）

两台主机从同一 Git 提交独立构建。核对[程序和归档摘要](release-4-evidence.md)后，以临时仓库进行 SSH Git 候选交付。单独的 Git 测试和带双端策略核对的复测均通过。首次带策略检查时分类器和两个模型组超时，未派工；随后两端各三次预检一致，但超时原因尚未确定。

复测中两个 Worker 完成一次集成，原检出保持干净，临时引用已删除。独立丢回执场景恢复原尝试，未重复派工；错误来源和未知基线均被拒绝。策略核对没有调用真实模型，也没有验证客户端断开期间的真实推理。

## 历史公开合并提交复现

[PR #4](https://github.com/jyniki/swarm-runtime/pull/4) 合并提交 `40a41d52a0a840574efa23fa22c41d1e21c6e53d` 已在 macOS arm64 和 Linux amd64 分别原生构建。Linux 节点直接从 Git 获取源码。使用干净检出、Go 1.27.5 和已核对的模块缓存，在仓库根目录执行：

```sh
trial=$(mktemp -d)
GOTOOLCHAIN=local GOENV=off GOWORK=off GOPROXY=off go mod verify
GOTOOLCHAIN=local GOENV=off GOWORK=off GOPROXY=off CGO_ENABLED=0 \
  go build -mod=readonly -buildvcs=false -trimpath -ldflags='-s -w' -o "$trial/swarmctl" ./cmd/swarmctl
python3 -B integrations/smoke.py "$trial/swarmctl"
python3 -c 'import hashlib, pathlib, sys; print(hashlib.sha256(pathlib.Path(sys.argv[1]).read_bytes()).hexdigest())' "$trial/swarmctl"
```

`-buildvcs=false` 对齐无 `.git` 的发布源码包，`-s -w` 对齐发布链接选项。漏掉链接选项会改变程序摘要。两端均通过 CLI、MCP、HTTP/SSE、三种来源绑定、重启、去重和隔离 Git 集成检查。

| 原生平台 | `40a41d5` 构建 SHA-256，与 `87a670b` 对应程序一致 |
|---|---|
| darwin-arm64 | `8b4ecec81d5689a2938d3d09ea4eb34e156d61f88d7b3e177278aad65b028639` |
| linux-amd64 | `632c729635a87acf765e0ce109cb981f038ef03ae4743ebbc5d78550b09211f8` |

## 真实模型基线

`87a670b` 在两个节点完成 10 个混合 Run 和 6 个断线 Run（120 秒和 300 秒各三次），共 97 次生成请求。重启专项另计：在审批前重启，恢复后只新增一次评审；集成发生在重连后，不计入断线完成数。详见[同批证据](release-4-evidence.md)。复现程序摘要不增加样本数，也不能替代新候选的远端验收。

## 复现

在 Runtime 源码树中先构建同批次成品，再在有权限的隔离节点运行：

```sh
python3 -B integrations/stability_gate.py \
  --execute --host rt_dev --node-version v26.15.0 \
  --candidate /absolute/path/to/runtime-87a670b \
  --series hybrid --output /absolute/path/to/report/hybrid

python3 -B integrations/stability_gate.py \
  --execute --host rt_dev --node-version v26.15.0 \
  --candidate /absolute/path/to/runtime-87a670b \
  --series offline --output /absolute/path/to/report/offline
```

`hybrid` 固定 10 个独立真实模型样本；`offline` 固定 3 个 120 秒和 3 个 300 秒断线窗口。两个批次都要求候选 SHA 与构建摘要一致，任何额度耗尽、SHA 不符、未知回执或契约漂移都应立即停止该批次。

## 仍未包含

本记录不替代正式 Orca Bot 宿主、Studio 前台辅助功能、Developer ID/公证、关机续跑、远端常驻接管或维护者合并审阅。这些是独立放行门槛，不应从本批结果推断已完成。
