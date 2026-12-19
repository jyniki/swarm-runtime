# 双机 Git 交付、回执核销与客户端离线演练

## SW-012 / 013 / 022 · Go 节点

仅在已授权测试节点运行，使用两端自建的临时 Demo。需要 Git、Python 3.10+、已验证主机密钥的非交互 SSH、两端同版 Go Runtime；远端预装 `~/.local/bin/swarmctl`，按获批安装记录提供其 SHA-256。脚本不安装包、不传凭据、不读写业务项目、不注册常驻服务。默认 CI 不调用这些双机脚本。

```sh
make build
python3 -B integrations/dual_node.py --host rt_dev --peer-sha256 "$PEER_SHA256"
python3 -B integrations/dual_node.py --host rt_dev --peer-sha256 "$PEER_SHA256" --git --models
```

- 默认只跑固定只读动作。两端独立生成相同 Git 基线，核验来源、完整 SHA、版本和挑战。错来源与未知 SHA 在执行前拒绝。`swarmctl nodes check NODE PROJECT [--base SHA] [--models] [--write]` 可独立预检。`--models` 核对双组策略指纹，本身不发生成请求。
- `--git` 在此次 Linux 临时目录创建专用裸仓库。远端 Worker 仅创建 `refs/swarm/candidates/<attempt>`，本机经 SSH Git 取回，检查提交、唯一父提交、补丁摘要、文件清单及范围，再集成到 Worktree。只清理本次 Demo 的引用并校验旧值；真实通道不自动清理。新代码拒绝多个推送地址和执行期间目的地漂移，不随推标签。两端都更新后才能将发送侧限制计入跨机验收。
- 固定故障样本在远端写完回执后断开专属 SSH 子进程。Run 阻塞、原尝试状态未知；同键重投不新增 Run，禁止直接重试，`recover` 用原尝试取回结果。固定动作日志、回执数、临时 Worktree 和双方清理独立核对。
- 显式追加 `--live`（须同时 `--git --models`）会使用两端已经配置的真实模型并产生费用。再追加 `--studio-dir /absolute/path/to/swarm-studio` 改为独立 Swift 原生桥提交，跳过 CLI 的其他任务。每个入口要求 1 Run、2 个执行时间重叠的成功 Worker、1 次集成，独立重放验证并核验原检出干净。Studio 桥不等于窗口实操。

2026-12-19：`rt_dev` 已安装 Linux Go 版 `12f8c04`，与开发中的 macOS 版均为 `2.0.0-dev` / `swarm/2`，构建不同。真实混合 CLI `bf1100d9bbb42bf1f3641787` 和 Studio 桥 `08f69a7d5ee106bed0ff3801` 分别通过。Studio 首次样本阻塞，未确定原因，独立重跑通过。实际生效推理强度未观测，不由发送值推断。

## SW-014 · 客户端离线边界

`python3 -B integrations/remote_continuity.py --host rt_dev` 使用临时 Linux 协调器与固定动作。第一条专用 SSH 会话退出后才允许第二个依赖任务启动；第二条会话复核同实例、交付、重复请求与回收。按远端单调时钟比对时间，不切断系统网络或改动电源。样本 `5085aa54312a019d6bf66100` 在客户端离开约 8 秒期间完成后续调度与验证，重连仍为原 3 次尝试。无模型请求；远端常驻、网络分区与跨机迁主仍须独立验收。

## SW-020 / R10 · 同一实例的停机交接

新实例通过 `init` 同步建立 `coordinator.json`。缺失、无效或与实例身份不符时拒绝启动，禁止为已有实例自动补写。默认 `serve` 等价于 `serve local 1`；命令中的 owner 是同一状态目录的启动标识，不能充当跨机授权或身份认证。

1. `swarmctl coordinator status` 查询允许启动的 owner 与代次。先在当前进程暂停或完成任务并核销在途结果；授权范围内停止原用户服务，防止它自动重启。仅检查状态不停止服务。
2. 原进程已经退出、无执行中或未知尝试时，可以执行 `swarmctl coordinator transfer local 1 standby`。它只更新同一实例的启动代次，保留 SQLite、预算、命令与回执。实例已占用、旧代次重放、任务尚未排空、在途结果未知均拒绝。
3. `swarmctl serve standby 2` 重新使用原状态目录。回交也要停机并执行 `swarmctl coordinator transfer standby 2 local`，下次应显式 `swarmctl serve local 3`。旧 `serve` 不再有效，需先按实际代次同步用户服务模板。未启用常驻前不要注册模板。

这是同一文件系统和状态目录的单写者保护。不能复制状态目录到多台机器后并发启动，也不能用它证明网络分区下的仲裁。跨机接管、远端常驻、Mac 关机续跑仍须独立部署与验收。

## 复验命令与证据

在隔离 Linux 目标节点自行获取同版代码与候选，确保来源与 SHA-256 已核对。在同版源码目录执行 `python3 -B deploy/verify_node.py /path/to/unpacked/bin/swarmctl`。仅接受本机架构匹配的 Linux ELF，输出实际二进制摘要、系统和架构；自行建立并销毁临时实例，连续验证启动抢占拒绝、离线交接 `1 → 2 → 3`、旧代次拒绝、两套 Go 实例、模拟 SSH 断连后的 Git 候选恢复。使用 `--local` 可在 macOS 演练，但输出明确标记 `linux_native=false`。此脚本不会安装或启用后台服务。
