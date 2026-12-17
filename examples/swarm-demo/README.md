# Swarm Demo · T3 原生 ACP 试点

在此目录运行 `python3 test_t3.py`。需要已安装的 T3、swarmctl、Git 和 Python 3。测试使用临时 HOME、T3 服务、Swarm 状态目录、回环端口和单独 Git 仓库，结束后清理。仅运行自带的合成 Python 样例，不启用真实推理，不查询既有业务项目。

启动链路：T3 thread start --provider swarm-demo → T3 的 acpRegistry 本地命令 → adapters/swarm_acp.py → Swarm Runtime → 固定测试及集成复验 → T3 收到带 Run ID 的消息。

验收标准：单一 Run、100 个区间合并用例及集成复验通过、状态 awaiting_review、原 Git 工作树干净。演示适配器只允许本次临时 Demo 目录和固定指令，不是通用 ACP 实现。
