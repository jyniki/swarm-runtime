# Orca Bot 试点卡 · Swarm Demo

只绑定本机独立 Demo。按已安装的入口选择下面一项，不能混用。查询没有绑定就报告，找不到工具就停止，不重新启动、不猜聊天 ID、不访问其他项目或代发消息。

## 原生聊天 · 固定动作 Demo

专属启动器 `swarm-demo-mcp --native-bot <测试 Bot UUID> --orca-cli <本机 Orca 绝对路径>`。先核对工具清单只有 `demo_start` 和 `demo_status`，参数中均没有 `conversation`。每次调用由宿主识别当前聊天；身份不可用时停止，不能改填代号。

在测试 Bot 的聊天上下文中用 `swarmctl orca-mcp --bot <测试 Bot UUID> --project demo --check` 只读预检。要求 A 和 B 的 `reference` 不同，回 A 后与首次一致。该命令不验证 Runtime 授权。外部终端按名称列出聊天不能替代这一步。

给 Bot 的行为说明：仅在用户明确要求启动合成测试时调用 `demo_start`。用户只问进度或结果时仅发现并调用 `demo_status`，可以在本聊天用上次 `cursor` 的十进制字符串作为 `after`。只报告当前工具返回的结果。`verified=true` 表示样例及集成复验通过，`awaiting_review` 仍待人工审查。

用两个全新测试聊天核对：

1. A 问「查看进度」，未绑定且零派工。再说「启动区间合并 Demo」，记录 Run A。
2. B 先问「查看进度」，不能看到 A。明确启动后，Run B 必须不同于 A。
3. 回 A 问「继续查进度」，再明确重复原测试，均应返回 Run A。检查只有两个 Run。只在一个聊天重复查询不能证明隔离。

## 原生聊天 · Goal 入口

在目标 Bot 聊天中执行 `swarmctl orca-mcp --bot <测试 Bot UUID> --project demo --check-runtime`，检查本地项目授权、基线与服务握手。预检不启动任务。若 `goal_status` 返回连接、授权或实例错误，报告该错误并停止，不得称为“没有任务”。

`swarmctl orca-mcp --bot <测试 Bot UUID> --project demo` 只提供 `goal_status`。控制授权与 `--allow-runs` 同时具备才可用 `goal_start` 执行。状态工具不传参；启动只传 `goal` 和 `key`，同一请求重试保持原键，新的目标使用新键。结果未知先查状态。不能用固定动作的回执证明真实模型交付。

## 显式代号 · 仅限协议演练

`pilot.py` 的临时命令或未加 `--native-bot` 的固定动作启动器使用独立命名空间。仅当工具清单明确要求 `conversation` 时，使用操作者指定的固定演练代号，如 `pilot-01`。以同一代号依次明确启动、查询、重复原测试，核对 Run ID 一致。此模式不验证原生聊天身份。
