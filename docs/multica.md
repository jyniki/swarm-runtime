# Multica Demo · 确认一次用户取消

`integrations/multica/confirm_cancel.py` 是一次性本机命令。它只确认**已在 Multica 取消**的测试任务，不发起取消、不启动后台服务。需要由执行取消的成员在独立客户端中紧接 `issue cancel-task` 调用。Multica 0.16.1 在任务取消后会使任务令牌失效；`SIGTERM`、`SIGINT`、接口返回 401 或守护进程退出都不能单独证明用户取消。

## 运行

```sh
python3 -B integrations/multica/confirm_cancel.py --help
```

在专用隔离 Demo 的成员客户端内，预先设置 `MULTICA_SERVER_URL`（`http://127.0.0.1:<端口>`）与 `MULTICA_WORKSPACE_ID`。以下示例由该客户端提供专用成员令牌的标准输入管道；不要把令牌填进参数、Profile 或配置模板。`$DEMO_ROOT` 是私有实例根目录的绝对路径，`$ISSUE` 与 `$TASK` 是完整的 Multica Issue 和任务 UUID，`$RUN` 是该 Issue 原始发起的 24 位 Swarm Run ID。

```sh
python3 -B integrations/multica/confirm_cancel.py \
  --root "$DEMO_ROOT" --issue "$ISSUE" --task "$TASK" --run "$RUN" <&3
```

这里的文件描述符 3 由调用方预先连接到只提供一行临时成员令牌的管道。用 Python 调用时，可直接使用 `subprocess.run(..., input=token + "\n", text=True, check=True, env=...)`。完整示例见源码包 `integrations/multica/lab.py` 的 `confirm()`。未传令牌或传入任务令牌、守护进程令牌均拒绝；不会读取日常登录态。Profile 仅接受 Multica 注入的 `mat_` 任务令牌。原始绑定由协调器计算，要求 `origin_session=true`，缺少此字段的旧服务不会签发证明。

## Goal 模式的成员取消

Goal 模式由 Multica 成员在原 Issue 上发起取消后，使用独立的本地确认命令向原始 Swarm Run 发送一次 `cancel`。命令先核对唯一历史任务、成员身份、Issue 标题和工作区，再核对 `source=multica`、原始 `reference`、项目基线、目标、代次、修订及当前 Run。它只允许活动的原始 Goal，禁止 Worker 已开始、未知尝试、重复任务、错误 Run、过期取消或另一 Issue 借用回执。它不接受任务令牌、守护进程令牌或日常登录态，也不重试不确定的取消。

```sh
python3 -B integrations/multica/cancel_goal.py \
  --root "$MULTICA_DEMO" --runtime "$RUNTIME_DEMO" \
  --address "$SWARM_ADDR" --issue "$ISSUE" --task "$TASK" --run "$RUN"
```

成员客户端需要把临时成员令牌通过标准输入提供给命令；命令只返回已送达 Runtime 的确认，调用方仍需读取原 Run 的最终 `cancelled` 状态。取消不会生成交付、评论或新 Run。本机 `lab.py --cancel-goal` 使用回环 Multica 与 Runtime Demo 验证了错误成员、未取消任务、错误 Run、重复签发和成功成员取消。

## 适用范围

- 仅接受 `lab.py` 布局：当前用户的 `0700` 实例根目录、`demo/` 和 `state/`，`0600` 的 `adapter.json`、`state/config.json` 和 `state/api.token`，明确启用 `cancel_receipts` 和 `demo_sessions`，只配置独立的 `demo` 项目、无扫描根目录或远端节点。两个 API 都必须在不同的 IPv4 回环端口。命令不调用配置中的可执行文件，不跟随 API 重定向，也不使用代理。
- 先复核 `/api/me`、Issue 的工作区、项目及指派，再核对活动过的任务属于该 Issue 和 Agent；只有 `cancelled_by.type=member`、成员 ID 与调用者一致、没有改派或其他失败原因的取消才可放行。服务端 `completed_at` 至签发时须不足 5 秒。再向 Swarm 读取 Run 及当前会话，验证原始来源、会话指纹、实际 Demo 目录和运行状态。附加到 Orca、T3 或其他 Issue 创建的 Run 不符合条件。
- 先独占创建 `cancel-<任务 UUID>/`，再原子发布 `receipt.json`。收到信号的 Profile 最多等待 2 秒，只接受 2 秒内签发且工作区、Agent、Issue、任务、Run 完全一致的本地证明，消费后删除文件、保留目录防重发。未配置、查询失败、超时、重放和目标不匹配时只脱离。签发成功不代表取消已经执行，调用方须检查 Swarm 的最终状态；不要以删除目录的方式重试。
- 这是可信本机同一用户下的进程协作，文件证明没有数字签名，不能隔离同一用户下可任意修改状态目录的程序。未提供多租户或跨机器确认。独立确认命令不接收外部回调，未自动接入任何正式宿主。

## 隔离复验

使用已构建的候选 `swarmctl`、本机 Multica、T3、Go、PostgreSQL 17 和干净的 Multica 0.16.1 源码目录：

```sh
python3 -B integrations/multica/lab.py /path/to/clean/multica-v0.16.1
```

该脚本新建临时工作区与合成 Issue。已复验裸 `SIGTERM` 后 Orca 发起的 Run 继续验收，显式成员取消只中止匹配的 Run，错误令牌、未取消任务、错误 Issue、异来源 Run、同来源异 Issue、重复签发和过期均拒绝。联调结束时临时实例与回执一起回收。
