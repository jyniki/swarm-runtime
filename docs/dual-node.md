# SW-012：双机离线 Demo 与丢回执恢复

## 运行方式

仅对明确授权的测试节点运行。先用本机 `make build` 构建协调器，再从仓库根目录运行：

```sh
python3 -B integrations/dual_node.py --host rt_dev --bin bin/swarmctl
```

两端需要 Git、Python 3.10+ 和现有的非交互 SSH 连接。测试强制使用已验证的 SSH 主机身份，不开启端口转发。仅通过 SSH 标准输入发送本项目编写的临时 Python 脚本及配置，远端不接收 Go 可执行文件、安装包、用户仓库、缓存或访问凭据。临时 Linux 脚本节点 `allow_jcode=false`，运行固定、只读的 `identify` 动作，不产生模型费用。默认 CI 不会运行该脚本。

## 验收流程

1. Mac 与 `rt_dev` 在各自新建的临时目录中独立生成相同的极小 Git 仓库。固定 Git 提交时间与作者；`example.invalid` 只是离线的仓库标识，不访问它。代码基线必须是同一完整 SHA。向真实 `swarmd` 提交一条混合执行任务，两端读取提交后由本机执行集成检查。
2. 模拟**远端动作已完成、回执在返回前丢失**。在临时包装器确认 `receipt.json` 已落盘后，只终止这次测试单独创建的 SSH 客户端。该连接显式禁用 ControlMaster 复用；不操作其他进程、网络或防火墙。Run 应进入 `blocked`，尝试变为 `unknown`。使用相同事件键重复提交仍返回原 Run，`retry` 必须被拒绝；执行 `recover` 按原始请求指纹与 Attempt ID 核对远端回执，进入 `awaiting_review`，并且只有一次 Worker 尝试。
3. 本机额外生成一个仅本地存在的提交。远端 Git 核验新基线失败，必须阻断动作。通过独立远端调用计数确认只有第 1、2 步各执行一次，仅 2 个通过预检的尝试生成回执，错 SHA 不发出 `node-exec`，远端无残留任务工作树。
4. 停止测试协调器。移除本机临时实例；远端只清理由本次创建且校验过随机目录名和所属标记的临时目录。若连接本身无法恢复，人工核实该临时目录后处理，不能据此触发第二次派工。

## 2026-12-18 历史验证结果（预检前的旧记录）

使用功能分支单独构建的 `bin/dual-test` 在 Mac 和 `rt_dev` 上运行，结果如下：

```json
{
  "baseline_sha": "cf8a3c058e94f947d4eb63b40a7bff6223ec8852",
  "local_cleanup": true,
  "lost_receipt": "blocked, duplicate suppressed, original attempt recovered",
  "parity": "matched",
  "receipts": 3,
  "remote_action_count": 2,
  "remote_cleanup": true,
  "unknown_sha": "rejected before worker action"
}
```

验证范围为真实跨机 SSH、同基线分片、完成后丢回执、拒绝未知 SHA 与临时资源回收。`awaiting_review` 仍为待人工复审。未验证任意时刻的网络分区、在执行中途的断连、跨机写入候选、远端常驻服务、Mac 休眠或真实付费模型并发。

## SW-012 / SW-013 / R9 · 节点预检与 Linux 原生边界

当前跨机执行在发起 Worker 前增加 `node-probe`。探针只发送协议、Runtime 版本、随机挑战、项目别名、基线 SHA、origin 指纹、候选写入意图和（模型任务时）策略指纹；不发送任务正文、源码、令牌或远端路径。远端回传协议、版本、实例、操作系统、架构、挑战摘要、核验后的基线和 origin。缺失、错实例、错版本、错基线、项目漂移、候选通道未登记或策略不一致均在派工前拒绝。`swarmctl nodes check NODE PROJECT [--base SHA] [--models] [--write]` 可单独执行同一只读检查。

Go 节点必须使用同版 `swarmctl`，节点状态库仍按 `swarm/2` 新实例规则初始化；Python 节点仅保留 SW-012 的只读固定动作，显式拒绝模型和候选写入。跨机写入必须走受控 Git candidate ref，父提交、补丁范围、内容摘要和重复 ref 逐项复核。无成功回执时 Run 进入 `unknown`；恢复用原 Attempt、原协议和原请求指纹读取 `node-receipt`，不生成新 Attempt。预检不等于候选传递成功，也不等于真实 Linux Go 执行。

本机与 `rt_dev` 当前实测边界（2026-12-19）：`rt_dev` 是 Linux `x86_64`，可用 Git、Python 和 Magpie，但没有 Go、`swarmctl` 或 `swarmd`。因此已通过的 `integrations/dual_node.py` 是临时 Python 只读节点的真实 SSH、基线、丢回执、恢复和清理证据；不能宣称 Linux Go 原生节点通过。`make linux` 仅是交叉构建，原生 Linux 放行必须在装有同版 Go 节点的独立环境重跑 `nodes check`、固定动作、候选通道和故障恢复。Docker Desktop 本机 socket 当前不可用，未启动或写入任何容器。

节点常驻仍由每台机器自己的用户服务托管。`swarmd` 退出后不自动接管另一台协调器；接管前必须清点在途、确认唯一代次和未核销操作。SW-020 仍未开放多主自动切换，关机后续跑不能以远端 Worker 在线替代远端总控在线。

## SW-020 / R10 · 同一实例的停机交接

新实例通过 `init` 同步建立 `coordinator.json`。缺失、无效或与实例身份不符时拒绝启动，禁止为已有实例自动补写。默认 `serve` 等价于 `serve local 1`；命令中的 owner 是同一状态目录的启动标识，不能充当跨机授权或身份认证。

1. `swarmctl coordinator status` 查询允许启动的 owner 与代次。先在当前进程暂停或完成任务并核销在途结果；授权范围内停止原用户服务，防止它自动重启。仅检查状态不停止服务。
2. 原进程已经退出、无执行中或未知尝试时，可以执行 `swarmctl coordinator transfer local 1 standby`。它只更新同一实例的启动代次，保留 SQLite、预算、命令与回执。实例已占用、旧代次重放、任务尚未排空、在途结果未知均拒绝。
3. `swarmctl serve standby 2` 重新使用原状态目录。回交也要停机并执行 `swarmctl coordinator transfer standby 2 local`，下次应显式 `swarmctl serve local 3`。旧 `serve` 不再有效，需先按实际代次同步用户服务模板。未启用常驻前不要注册模板。

这是同一文件系统和状态目录的单写者保护。不能复制状态目录到多台机器后并发启动，也不能用它证明网络分区下的仲裁。跨机接管、远端常驻、Mac 关机续跑仍须独立部署与验收。

## 复验命令与证据

在隔离 Linux 目标节点自行获取同版代码与候选，确保来源与 SHA-256 已核对。在同版源码目录执行 `python3 -B deploy/verify_node.py /path/to/unpacked/bin/swarmctl`。仅接受本机架构匹配的 Linux ELF，输出实际二进制摘要、系统和架构；自行建立并销毁临时实例，连续验证启动抢占拒绝、离线交接 `1 → 2 → 3`、旧代次拒绝、两套 Go 实例、模拟 SSH 断连后的 Git 候选恢复。使用 `--local` 可在 macOS 演练，但输出明确标记 `linux_native=false`。此脚本不会安装或启用后台服务。

本轮 macOS `arm64` 的 `--local` 演练通过，Go 专项另验预算继承、未知操作禁止移交、候选发布回执丢失后只读核销、候选引用被篡改时拒绝核销。远端 `rt_dev` 只读临时 Python 节点复验：基线 `cf8a3c058e94f947d4eb63b40a7bff6223ec8852`，共 2 次动作、2 份回执，错 SHA 被探针提前拒绝，原尝试恢复成功，双方临时资源已清理。跨机真实写入未启用。
