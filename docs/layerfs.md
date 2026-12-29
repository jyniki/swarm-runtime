# SW-016 · 从 LayerFS 挂载直接生成候选补丁

Worker 仍从固定 Git 基线创建独立的临时 Worktree，按依赖顺序应用已验收补丁，再用 `git write-tree` 固定该任务的实际输入。首次使用这个输入时仍需把 Git 文件复制到 LayerFS 种子，相同 Run 内相同树可以复用种子。

任务结束后，Git 直接读取挂载目录。`--git-dir` 指向临时 Worktree 的 `.git` 指针，`--work-tree` 明确指定该任务的挂载目录。`git add -A -- .` 从挂载根目录执行，完整暂存 Git 可见的修改，再将索引与任务输入树比较。这样不再清空临时工作目录或把整棵输出树复制回来。主检出的文件和索引保持原样；Git 的对象库仍由关联的 Worktree 共享。

变更路径逐项校验，重命名按删除和新增两个路径验收。未通过写入范围检查时，不生成可交付补丁，也不请求 LayerFS 提交。挂载根目录不能是软链或含 `.git` 元数据，外部软链、嵌套 Git 元数据和特殊文件继续由原有检查拒绝。成功后仍生成完整的二进制补丁、摘要和 LayerFS 检查点，最终交付在另一个干净的 Git Worktree 中重放并验证。

## 选择工作区

在执行 Worker 的实例 `$SWARM_HOME/config.json` 中设置 `workspace`，在隔离的新实例复验后再用于任务。混合运行时每台执行主机单独配置；不跨机共享挂载。LayerFS 与存放大文件的 Git LFS 无关。

|设置|Worker 工作目录|
|---|---|
|`git`（默认）|临时 Git Worktree，不需要 LayerFS。|
|`layerfs`|强制使用 LayerFS；只读任务不会提交检查点。|
|`auto`|仅在 PATH 发现 `layerfs` 且任务声明写范围时使用 LayerFS。能找到命令不表示驱动可用；选择后挂载失败不会静默降级。|

LayerFS 2.0 写任务的 `workspace commit` 必须返回完整的 66 位小写十六进制 `commit`，缺失或格式不合法不能发布候选。成功 Worker 的远端回执与重启恢复使用同一规则，拒绝未知执行引擎、Git 或只读任务夹带的检查点。格式核对不是内容验证；Git 补丁仍需独立重放和检查。遇到未核实的成功回执，先核销原尝试，不能仅凭补丁自动放行。

在 Studio 的执行记录查看实际 Worker 隔离方式。受限快照仅传 `result.engine` 和适用时的 `result.checkpoint_recorded` 布尔值，不暴露原始检查点。复用不代表新增执行，未报告也不等于未记录。最终交付位置是 Git Worktree。

## 本机合成对照（2026-12-25 · Runtime `a5fbabb`）

只跑固定本地动作，新增一个 5 字节文件。合成依赖目录为 512 个 8 KiB 文件和 1 个 8 MiB 二进制文件，总计 12 MiB。每次测试在同一个 Run 内按 Git、LayerFS 顺序交替跑四轮；第一轮为本 Run 首次使用，后续三轮复用 LayerFS 种子。计时覆盖整个 `runWorker`，包括创建临时检出、动作、产物生成、检查点和卸载清理，不包含总控、模型调用或最终集成。未清系统缓存。

|后端|首轮 ms|后续三轮 ms|后续中位数 ms|
|---|---:|---|---:|
|Git|305|252 / 253 / 254|253|
|LayerFS 直接读取|668|438 / 426 / 434|434|

8 次尝试的补丁 SHA-256 都是 `d9e72869196e917d2a95f933c30edaef885d55a39d5d20672ab86ab2ca4012d5`。已移除一轮完整的用户态回拷，但 Git 仍需扫描目录和读取内容。样本小，Git 对照本身也存在时间波动，不能据此断言稳定提速或提升并发上限。该样本中纯 Git 更快。尚未测量磁盘峰值、常驻进程峰值、超大依赖及多节点吞吐。

同版本的[2 / 4 / 8 任务并行容量实测](capacity.md)记录小文件负载的磁盘、RSS、吞吐与清理。它与上表的大依赖投影耗时使用不同负载，不能直接比较。

## 复验与异常处理

```sh
go test -run '^TestDetachedProjection$' -count=1 ./internal/engine
SWARM_TEST_LAYERFS=1 go test -race -run '^Test(LayerFSProjectionParity|LayerFSShared)$' -count=1 ./internal/engine
SWARM_TEST_LAYERFS=1 SWARM_MEASURE_LAYERFS=1 go test -run '^TestLayerFSProjectionCost$' -v -count=1 ./internal/engine
```

第一项无需安装 LayerFS，检查同长度改写、越界新文件、非法链接与原检出隔离。第二项实际挂载，核对两个后端基于前驱补丁生成的哈希、二进制、重命名、删除、可执行位、软链、越界删除拒绝与最终集成结果；另含并行共享种子用例。第三项显式开启计时，不作为 CI 速度门槛。测试在独立目录中运行并检查对应挂载和守护进程回收。

与原 Git 路径一致，Git 忽略的未跟踪文件不是候选内容；写入范围检查针对补丁，不构成操作系统沙箱。Git 只记录常规文件的可执行位，不保存完整 POSIX 权限、ACL 或扩展属性。依赖特定文件系统语义的项目应先单独验证。出现挂载或投影异常时本次尝试失败，不会静默重跑；后续可在独立配置中显式选择 `workspace: git`。
