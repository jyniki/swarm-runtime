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
3. 本机额外生成一个仅本地存在的提交。远端 Git 核验新基线失败，必须阻断动作。通过独立远端调用计数确认只有第 1、2 步各执行一次，3 个尝试都有回执，远端无残留任务工作树。
4. 停止测试协调器。移除本机临时实例；远端只清理由本次创建且校验过随机目录名和所属标记的临时目录。若连接本身无法恢复，人工核实该临时目录后处理，不能据此触发第二次派工。

## 2026-12-18 验证结果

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
