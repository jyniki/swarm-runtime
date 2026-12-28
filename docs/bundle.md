# SW-019 · 多仓候选集联合放行

`integrations/bundle.py` 是本地协调客户端。一个 `bundle` 对应多个独立 Git 基线与多个实际 Swarm Run，全部验收成功才原子写出一份交付清单。协调客户端不提交、合并、推送或发布业务分支，也不让一仓的脚本进入另一仓目录。每个 Run 的工作区和证据由原 Runtime 持有。

## 离线实测

在源码根目录执行 `make build` 后运行：

```sh
python3 -B integrations/test_bundle.py bin/swarmctl
```

测试自动构造 `contracts`、`api`、`client` 三个临时 Git 仓，独立本机服务和私有状态。调用的是注册的固定合成命令，不使用外部项目、远端 Git 或模型。已实测：契约仓待审时不创建下游、原提交交付后故意丢弃客户端回执再重启协调器仍复用同一 Run、两下游独立执行、三份检查与审批通过后生成清单、反复验证不重复派工。缺失 SHA、环依赖、同 ID 更换清单、候选漂移、篡改交付文件、契约内容不一致与上游失败都拒绝放行。

## 清单约定

以下仅示意自建 Demo。`base` 必须替换为各仓真实完整 SHA（40 或 64 位小写十六进制）；别名必须提前登记到本地 `config.json` 的 `projects`。`produce` 和 `verify` 是示例中配置的固定命令名。另见 `integrations/test_bundle.py` 的可运行示例。

```json
{
  "bundle": "schema-demo-01",
  "repositories": {
    "contracts": {
      "base": "<contract-sha>", "depends": [],
      "request": {"goal":"更新契约", "commander":"manual", "checks":["verify"], "tasks":[{"id":"update", "action":"produce", "goal":"写入新版本", "write":["schema.txt"]}]}
    },
    "api": {
      "base": "<api-sha>", "depends": ["contracts"],
      "request": {"goal":"API 匹配契约", "commander":"manual", "checks":["verify"], "tasks":[{"id":"update", "action":"produce", "goal":"匹配协议", "write":["schema.txt"]}]}
    },
    "client": {
      "base": "<client-sha>", "depends": ["contracts"],
      "request": {"goal":"客户端匹配契约", "commander":"manual", "checks":["verify"], "tasks":[{"id":"update", "action":"produce", "goal":"匹配协议", "write":["schema.txt"]}]}
    }
  },
  "contracts": [{"contracts":"schema.txt", "api":"schema.txt", "client":"schema.txt"}]
}
```

`depends` 指仓库之间的前置条件，不传输源码；需要共同交付的跨仓文件放进同一 `contracts` 对象，工具读取各 Git 暂存区中的对应普通文件并按字节比较。可以声明多组契约。各仓的 `checks` 仍需独立测试业务行为。为避免绕过基线与授权，工具仅接收固定的请求字段，默认 Worker 本地执行，跨机固定动作须逐仓显式指定。仅使用已审查的 manifest 和命令；`jcode` 或非 manual 总控可能产生费用。

## 跨机固定动作

`repositories.api` 可在 `base` 同级添加 `"peer":"peer"`，表示这一仓的所有 Worker 必须在已登记的 `peer` 节点上运行。每次提交、继续与复核同时要求 `--allow-peer api=peer`。多仓远端执行须逐项重复该参数，缺项、多项、重复或名称不符都拒绝。未指定远端的仓库继续在本机执行。参数不能授予 Runtime 未配置的权限。

- 仅允许 `commander=manual`、独立且明确写入范围的已登记固定动作。禁止任务覆盖节点、隐式 Jcode、仓内补丁依赖和候选选择。远端只向每仓配置的专用 Git 通道发布尝试引用，本地集成、检查与复核。远程动作会修改候选引用，启动前须确认该通道已获授权。
- 在创建首个 Run 前核对所有项目、Git 来源、基线及节点写通道。远端派工前再次核对实例。重入或放行时，实例、项目映射、节点、成功尝试、Git 引用、提交唯一父节点必须和记录匹配。远端实例与尝试证据均进入集合摘要。节点失联时拒绝放行，不转本地执行。候选提交对象须在复核时仍可读取。
- 2026-12-19 自建三仓实测：Mac 的 `contracts` 通过后解锁 `rt_dev` 的 `api` 和 Mac 的 `client`。正常交付与故意契约冲突各产生一份远端回执。错误来源、授权错配、节点覆盖、日志中实例漂移、工作区改动、契约不符与上游失败均拒绝；服务重启后复用原 Run。仅验证固定动作、单远端仓及临时专有裸仓，不代表跨仓发布事务或真实模型工作流。

```sh
python3 -B integrations/peer_bundle.py --bin bin/swarmctl --host rt_dev --release "$RELEASE" --peer-sha256 "$PEER_SHA256"
```

### 跨机 Demo 中断时

`peer_bundle.py` 在首次 SSH 前向标准错误写入 `host`、`remote`，派工前再记录本机 `local` 目录。请保留标准错误。成功时标准输出只有一份验收 JSON，须同时满足退出码 0 和 `cleanup: true`。正常交付和故意冲突共两份远端回执，回收前逐一核对任务 ID、成功状态、候选引用与提交。

失败时，最后一条诊断的 `stage`、`error` 记录首个故障。初始化未收到回执时，只尝试一次受限回收：须有本次初始化结束后写入的私有标记且没有任何任务。回收失败另记 `cleanup_error`。执行或验证结果未知时保留两端现场；`cleanup: unknown` 也可能是删除成功但响应丢失。`reconcile: true` 时先核对现场，**不要重跑原命令**，重跑会创建另一组 Demo。

```sh
python3 -B integrations/peer_bundle.py --host rt_dev --inspect "$REMOTE"
```

`REMOTE` 取诊断中的完整 `/tmp/swarm-bundle-…` 路径。此命令只统计该目录的任务及回执文件，不派工、不清理。目录缺失、初始化不完整、归属异常或连接失败均不能据此认定零任务。数量相等也不代表执行成功；对照本机 `local/state/bundles`、远端 `state/node-jobs` 及 `hub.git` 中的引用，确认无在途任务并留存证据后，才可清理此次 Demo 的独占目录。离线故障测试：`python3 -B integrations/test_peer_bundle.py`。

## 执行、恢复与复核

```sh
SWARMCTL="$PWD/bin/swarmctl" python3 integrations/bundle.py demo.json --wait 30
SWARMCTL="$PWD/bin/swarmctl" python3 integrations/bundle.py demo.json --verify
```

- `0 ready`：交付清单已生成；`0 verified`：使用 `--verify` 复核了已有记录和当前证据，无新建 Run。
- `2 pending`：到达轮询上限或等待人工审阅。输出各 Run 编号和阻塞状态。按项目门禁完成各自的审阅、明确授权后再运行原命令。未通过的仓不解锁下游。
- `1 blocked`：检查、权限、基线、来源、产物、网络或协议出现问题。本次不放行。已经启动的其他 Run 不会被擅自取消。先核对原 Run 和证据，再按原有恢复流程处理，不盲目创建重试。重做已批准的候选或更改清单应使用新 `bundle` 名称。

日志目录 `SWARM_HOME/bundles/<bundle>/`。由跨进程文件锁保证单写入者，`journal.json` 存储规范化输入摘要、Git 身份、Run ID、已核验候选。每仓请求键由输入摘要和仓库别名构造，响应遗失后可以安全重投。`delivery.json` 仅在所有仓达到 `ready`、检查存在、工作树干净（允许已核验的暂存差异）、补丁 SHA 与磁盘证据一致、共同契约通过且再次核对所有候选之后才原子更名。集合摘要为去掉 `set_sha256` 字段后，对排序的紧凑 UTF-8 JSON 做 SHA-256。

**放行要求**：执行实际交付前重新跑 `--verify`，匹配期望的集合摘要并得到 `verified` 才能使用。旧 `delivery.json` 是历史快照，单靠文件存在不构成有效放行。原子性仅针对一份清单，不包含跨仓 Git 事务、分布式写锁或外部仓库发布。恢复必须复用同一运行时实例与私有状态。
