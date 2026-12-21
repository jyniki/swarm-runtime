> 历史实现记录。当前构建见[本地候选验收](acceptance-v2.md)。

# 运行验收记录 · 2026-12-17

以下为开发机与临时测试节点的验收结果。`evidence.json` 只保留合成任务结果、模型观测和相对可核对的 UTC 时间，不含访问凭据、业务仓库内容和原始对话。可在 `sample-output` 目录运行 `python3 -B verify.py` 离线复核生成代码。

## 真实推理与代码交付

1. Codex 自动生成两个任务。两个独立 Jcode Worker 通过 Magpie 编码，LayerFS 分支分别写 double.py 与 square.py，集成到 Git Worktree，Codex 复审通过。
2. 最后一次发布构建用 Codex 规划，在两路任务运行中请求切换。两个 Worker 的记录从 14:27:00 UTC 附近开始，重叠约 7.12 秒。第一代交回两份结果，Claude Code 以第二代接管并完成评审。两个任务各执行一次，集成终态 `ready`。42 项断言全部通过。只新增两个文件，原工作目录未被修改。
3. 本轮 4 个模型请求均返回 200。入站 medium，Magpie 侧车记录为 DeepSeek Flash / low。上一次独立策略实验曾返回 GPT-6.2 Sol / low。证明参数传递和网关接入，不能据此判断哪种模型更优。目标档位没有直接观测，保留 unknown。估算值不包含所有分类和主控用量。

## 双机、工作台、并发

- Mac 与 rt_dev 独立生成内容相同的临时 Git 仓库，运行时核对两端 SHA；远端 Jcode 通过既有 Magpie 的 DeepSeek Flash 读取合成 README，返回 CRANE-17。远端使用 Python 只读节点，数据已回收。该次用显式手工计划，停在 awaiting_review。没有在服务器上安装持久服务或写入业务项目。
- Go 双端候选传递在本地临时 bare Git 仓库验证了默认拒绝、双端显式许可、回执复用、父提交及路径复核。未通过真实远端 Git 仓库发布候选。Linux amd64 静态可执行文件完成交叉编译，未在远端运行该构建。
- Orca 读取真实配对环境的仓库 ID。T3 读取临时服务的真实线程 ID。Multica CLI 通过本地模拟 Issue API 解析关联。使用合成记录验证同一 Run 同时绑定三个来源。未向工作台发送消息或变更共享数据。
- 用固定命令替代模型，测真实调度器、Git Worktree、候选补丁和集成。2、4、8、16、32 个作业的全部输出均正确，协调器记录峰值分别为 2、4、8、16、32；单轮墙钟 2.305、2.814、2.766、3.338、4.602 秒。只说明本机该次场景的正确性，不能外推真实 Agent 或生产吞吐。

## 自动化与负面路径

`SWARM_TEST_LAYERFS=1 go test -race -v ./...`：10 组通过，见 `tests.txt`。覆盖依赖、去重、循环拒绝、越界拒绝、空变更、验收修改文件、二进制及软链、候选选择、暂停恢复、取消、重启未知结果、二次协调器、API 认证、失效代次、只建新候选引用、复用基础快照、审查中变更二次拒绝。`go vet ./...`、`go mod verify` 通过。

已安装命令通过 `integrations/smoke.py`：HTTP、SSE 游标、MCP 握手及工具调用、重启后重复命令、三端引用和真实 Git 集成。`swarmctl route-check` 返回可用。未更改常用 Magpie 路由组。
