# Contributing to Swarm Runtime

感谢参与 Swarm Runtime。Runtime 是一个严格按目标、授权、证据和 Git Worktree 交付的执行服务。贡献需要保持当前 `swarm/3` 契约、单协调器事实来源和失败时停止的边界。

## 开始开发

需要 Git、Go 1.26.12 或更高版本，以及 Python 3.11 或更高版本。先运行：

```sh
git clone https://github.com/jyniki/swarm-runtime.git
cd swarm-runtime
make verify
```

默认测试使用临时 Git 仓库和合成上游，不调用真实模型，也不访问用户项目。真实 Magpie、Codex、Jcode、SSH 节点和工作台联调必须使用独立的自建 Demo，并在提交说明中单独标注。

## 改动规则

- 先阅读[代码地图](docs/runtime-packages.md)、[`docs/turns.md`](docs/turns.md)、[`docs/goal-contract.md`](docs/goal-contract.md) 和 [`docs/release-3.md`](docs/release-3.md)。
- 保持 `swarm/3` 的严格版本检查。协议不匹配时返回诊断，不迁移、不覆盖、不降级。
- 不新增第二套调度器，不让工作台直读 SQLite、直接派工或直接调用 Git、SSH、模型。
- 所有写入范围、授权、幂等、回执和未知副作用都要有正例和负例。
- 不在测试、日志或文档中提交凭据、Token、用户项目路径或原始模型提示。
- 新增代码避免解释性注释，优先使用清晰的类型、函数和测试表达不变量。

## 提交前检查

```sh
gofmt -w .
make verify
make acceptance
git diff --check
```

涉及协议、安装、发布、授权、恢复或安全边界时，必须说明测试范围和未覆盖的边界。真实模型试验不能替代离线测试，也不能放入默认 CI。

## Pull Request

PR 需要说明问题、行为变化、影响模块、验证命令和限制。破坏性变化必须说明当前协议、状态库、配置或 CLI 的影响。不要把 `bin/`、`SWARM_HOME`、SQLite 状态、模型日志或真实项目提交进仓库。

提交应尽量保持单一目的。维护者会优先审查授权、路径隔离、幂等、恢复和证据完整性，再审查交互和文档。
