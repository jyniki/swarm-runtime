# 远端同版验收

本页仅记录 `602b9f5` 的远端样本，以下命令和摘要与该提交绑定。验证[新候选](release-4.md)时，必须重新构建并核对相应提交和程序摘要。远端通过 Git 获取源码并在本机独立构建；本机不向服务器传输 Runtime 包。远端所有状态和 Demo 都在隔离目录中，禁止接触真实项目。

## 构建与摘要

`rt_dev` 使用 Linux amd64、Go 1.27.5 和 Python 3.12.16。系统默认 Python 3.10 未通过预检，使用隔离路径选择已有解释器后通过，未修改系统默认版本。服务器直接从 GitHub 获取 `602b9f578c7b4678874a8e2507cfec32b6e89f3d`，隔离安装到 `~/.local/opt/swarm/602b9f5/swarmctl`。与 macOS arm64 在相同 Go 版本下独立生成的两个程序、两个平台包、两个 SBOM 和 Demo 包逐项摘要相同。`local-check.json` 记录各自的宿主，不能要求两份 `SHA256SUMS` 完全一致。

## 已通过的远端固定动作

| 场景 | 结果 |
| --- | --- |
| Git 双节点候选交付 | 2 个 Worker、1 次集成；核对候选提交并移除临时 ref，源树干净；错误来源与错误摘要均拒绝 |
| 丢回执恢复 | 独立单 Worker 样本，原尝试恢复，无重复派工，交付哈希可复核 |
| 客户端断开 | 客户端离线 8.02 秒，重连前已收到 `awaiting_review` 回执，重连后原 Run、尝试和补丁一致 |
| 临时用户服务 | `systemd --user` 自动重启 1 次、受控移交 2 次，代次 1 → 1 → 2 → 3，4 个独立启动 ID。保留审批并抑制重复批准，重连后才验证交付 |
| [Studio 配对候选](release-evidence.md#验收对象)恢复 | 续期、重启、移交、撤销、只读、恢复共用一个 Run，2 个合成 Worker、1 次集成、0 个模型请求 |

断线交付和服务接管是两个独立 Run。前者在重连前已有交付回执（事件游标 8），后者在恢复审批后交付。两者各有三次尝试，补丁摘要均为 `11fa0d04d0ae39f30d3ac297f14a128c7338721bba2d0e776679525fe266adf2`，原检出干净，临时资源已清理。Studio 的 SSH 复验使用独立 Run，另验隧道换端口及只读权限。

这些动作使用合成任务和回环服务，不代表真实模型服务或远端常驻部署。Mac 没有关机；断线实验只关闭测试客户端。

## 复验命令

在上述 Runtime 提交中运行。第二条命令完成后追加 `--managed` 独立执行一次，用于验证临时用户服务。

```sh
python3 -B integrations/dual_node.py \
  --bin /path/to/release-output/swarmctl-darwin-arm64 --host rt_dev --release 602b9f5 \
  --peer-sha256 a64c94b59b919d92412d7c1e912c424908c81fd10e164bd4d35b5a454d472626 --git

python3 -B integrations/remote_continuity.py \
  --host rt_dev --release 602b9f5 \
  --peer-sha256 a64c94b59b919d92412d7c1e912c424908c81fd10e164bd4d35b5a454d472626
```

Studio 维护者在[验收对象](release-evidence.md#验收对象)指定的独立客户端提交中运行以下命令。`--runtime-source` 指向上面固定的干净 Runtime 检出。

```sh
python3 -B Packaging/ssh_recovery.py --execute --host rt_dev \
  --runtime-source /path/to/swarm-runtime \
  --runtime-commit 602b9f578c7b4678874a8e2507cfec32b6e89f3d \
  --peer-sha256 a64c94b59b919d92412d7c1e912c424908c81fd10e164bd4d35b5a454d472626 \
  --output /new/studio-remote-report
```

先核对源码提交、远端程序属主、权限、大小和 SHA-256，再运行固定动作。每次使用新输出目录；失败或未知回执不能重发命令覆盖证据。
