# Swarm Demo · 独立合成项目

只使用本目录自带的 `app/intervals.py` 和 `app/verify.py`。测试启动临时 Git 仓库、独立 HOME、回环端口和私有状态，不使用正式业务项目。需要 Python 3.11+、Git、当前分支构建的 `bin/swarmctl`；T3 联调另需 `t3`。单独试用 ACP 或 T3，分别在源码根目录执行 `make demo-acp` 或 `make demo-t3`，无需其他工作台。另有以下 MCP 和互操作专项：

```sh
make build
python3 -B examples/swarm-demo/pilot.py --check
python3 -B examples/swarm-demo/test_t3.py
```

`pilot.py --check` 用真实专属 MCP 子进程启动合成任务、读结果并重投检查。`test_t3.py` 在真实隔离 T3 服务中注册本地 ACP Provider，启动任务，显式将两个 MCP 来源关联到同一个 Run，再用原 T3 线程查询进度。只产生一条 Run、一次验证任务、一次集成。脚本结束后停止临时服务并清理临时数据。两种测试都不要求真实推理。详见 `docs/native-demo.md`。
