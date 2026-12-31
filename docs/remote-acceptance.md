# 远端同版验收

先核对两端源码与程序，再用隔离的 Git Demo 验证交付、断线和接管。以下命令只跑固定动作。真实上游的混合执行、长任务和常驻服务必须另验，见[放行范围](release-6.md)。

## 准备两端

1. 从 Git 分别检出同一完整提交。在 macOS arm64 和 Linux amd64 各运行一次[原生构建及验包](release.md)，各用一个全新输出目录。比较 `local-check.json` 的 `head`、`inputs_sha256` 和 `sha256`，核对 `preflight_only` 为 `false` 且 `unpacked_smoke_host` 是各自平台。不要直接比较两个 `SHA256SUMS`：其中的宿主记录不同。
2. 在 Linux 节点使用该机生成的程序。验收入口为 `~/.local/opt/swarm/<提交前七位>/swarmctl`，必须属于当前非 root 用户、为可执行的普通文件且不可被组或其他用户写入。受保护的安装目录及 `swarm/6` 实例保存授权令牌；可执行文件按官方安装器的 `0755` 模式安装，不得要求执行位不匹配的 `0700`。通过 SHA-256、提交和宿主构建记录绑定本次程序，不覆盖已有安装，不改变默认命令。SSH 别名需已验证，临时服务测试还需要可用的 `systemd --user`。
3. 在同一干净提交的 Runtime 根目录运行下面的命令。将 `RELEASE_DIR` 设为已核对的 macOS 构建目录，`CHECKSUMS_SHA256` 设为独立核实的本次 macOS `SHA256SUMS` 摘要，`PEER` 设为已批准的 SSH 别名。保留每一步的输出；失败或回执未知时先核销，不自动重发。

```sh
set -eu
: "${RELEASE_DIR:?}" "${CHECKSUMS_SHA256:?}" "${PEER:?}"
python3 -B integrations/release_verify.py "$RELEASE_DIR" \
  --host darwin-arm64 --checksums-sha256 "$CHECKSUMS_SHA256"
HEAD_SHA=$(git rev-parse HEAD)
PEER_SHA=$(python3 -B -c 'import json, sys; print(json.load(open(sys.argv[1]))["sha256"]["swarmctl-linux-amd64"])' "$RELEASE_DIR/local-check.json")
set -- --host "$PEER" --release "$(printf '%.7s' "$HEAD_SHA")" --peer-sha256 "$PEER_SHA"
python3 -B integrations/dual_node.py --bin "$RELEASE_DIR/swarmctl-darwin-arm64" --git "$@"
python3 -B integrations/remote_continuity.py "$@"
python3 -B integrations/remote_continuity.py --managed "$@"
```

可选：继续在同一 shell、同一 Runtime 根目录运行。`STUDIO_DIR` 指向独立 Studio 源码，`STUDIO_REPORT` 是两份源码目录以外尚不存在的输出目录。此项只验 Swift 桥接，不操作应用窗口。

```sh
python3 -B "$STUDIO_DIR/Packaging/ssh_recovery.py" --execute \
  --host "$PEER" --runtime-source "$PWD" --runtime-commit "$HEAD_SHA" \
  --peer-sha256 "$PEER_SHA" --output "$STUDIO_REPORT"
```

## 历史固定动作结果：Runtime `dc355b3` 与 Studio Build 96（不作为当前候选放行依据）

[构建与程序摘要](release-evidence.md)只适用于列明的提交。四项固定动作现场复验均未调用模型，使用不同的临时目录，测试后已清理。

| 检查 | 结果 |
|---|---|
| `dual_node.py` | 正常组两个 Worker、一次集成。单独丢回执后按原尝试恢复，无重复派工。两组都移除了临时候选引用，原检出干净；错误来源和基线被拒。 |
| `remote_continuity.py` | 客户端断开约 8 秒，重连前已生成 `awaiting_review` 回执，游标 8；重连后尝试和补丁不变。 |
| 加 `--managed` | 临时服务自动重启一次，受控移交再交回，代次 1 → 1 → 2 → 3。拒绝在运行时移交和旧代次启动，保留审批并抑制重复批准。此组在重连后才通过审批并交付。 |
| `ssh_recovery.py` | 换端口续期、重启、移交、撤销、只读及恢复共用一个 Run、两个合成 Worker 和一次集成。 |

## 前版样本：真实客户端与回环模型

以下样本仅说明试验设计，未验证新协议和本版 ModelKit。

CLI 和 Studio Swift 各自提交一项混合任务。每项均由本机和 Linux 各执行一个 Worker，远端经 Git 提供候选，本机核对引用和父提交后集成一次。两个补丁在独立检出中重放通过。远端流内明确报告额度耗尽但丢失最终回执时，协调器收到停止信号后没有新增续调；第一次重启仍为未知，按原尝试核销后确认耗尽，第二次重启没有重派。若两个信号均未送达，协调器获知前仍可能有请求发出。

两次独立离线试验均由 Linux 承担总控。退出测试客户端，关闭隧道与控制连接，保持 Mac 开机。远端规划和并行执行后，注入评审拒绝，复用已验证的独立任务，只重做序列化，再集成和复验。交付后重启临时服务并移交备用总控。表内交付和接管耗时从远端放行时刻计算，客户端断开时长用本机单调钟单独测量。

|事件流|客户端断开|交付已复核|备用总控已接管|
|---|---:|---:|---:|
|CR 分行|70.00 秒|53.86 秒|55.37 秒|
|混合换行、分段写入|80.02 秒|52.95 秒|54.58 秒|

两次均在重连前交付并接管，换端口重连、重新打开客户端后，原 Run、10 条尝试、事件游标 19 与交付摘要不变。两组均未代替用户验收。这些是独立故障注入结果，不是上面固定动作命令的预期输出，也不能证明真实供应商或物理断电恢复。
