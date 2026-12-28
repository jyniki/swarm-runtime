# Contributing to Swarm Runtime

感谢参与 Swarm Runtime。Runtime 是一个严格按目标、授权、证据和 Git Worktree 交付的执行服务。贡献需要保持当前 `swarm/6` 契约、单协调器事实来源和失败时停止的边界。

## 开始开发

需要 Git、Go 1.26.12 或更高版本，以及 Python 3.11 或更高版本。先运行：

```sh
git clone https://github.com/jyniki/swarm-runtime.git
cd swarm-runtime
make verify
```

默认测试使用临时 Git 仓库和合成上游，不调用真实模型，也不访问用户项目。真实模型、Codex、Jcode、SSH 节点和工作台联调必须使用独立的自建 Demo，并在提交说明中单独标注。

## 改动规则

- 先阅读[代码地图](docs/runtime-packages.md)、[`docs/turns.md`](docs/turns.md)、[`docs/goal-contract.md`](docs/goal-contract.md) 和 [`docs/release-6.md`](docs/release-6.md)。
- 保持 `swarm/6` 的严格版本检查。协议不匹配时返回诊断，不迁移、不覆盖、不降级。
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

修改公开 JSON 契约时，在安装了 `jsonschema==4.26.0` 的 Python 环境中运行 `make schema-check`。也可在 `make build` 后用 `uv run --no-project --with jsonschema==4.26.0 python -B integrations/test_public_schema.py bin/swarmctl`。此专项复用临时 Git 项目与回环服务，无需模型、账号或 SSH；默认构建与离线发布不安装 Python 依赖。Ubuntu CI 在独立的 Python 3.12 环境中运行该检查。升级依赖时同步更新 [Linux x86-64 wheel 版本与哈希](.github/schema-linux-cp312.txt)，包括传递依赖。

检查覆盖[六种公开响应结构](docs/swarm-6-schema.json)：健康、诊断、错误、回执、对话页及执行证据。管理员与工作台的健康字段不可混用。诊断覆盖配置拒绝、目录失败、两个 Agent 绑定探测和缺少必需工具；缺少 Jcode、指定的 LayerFS 或远端所需的 SSH 时，`doctor` 会失败，即使 `route-check` 已通过。模型调用行使用合成字段核验，缺少用量时保留 `null`，未确认的推理强度保留 `unknown`。Schema 校验结构，不代替投递哈希、授权、版本与任务身份的运行时核对。

## Pull Request

PR 需要说明问题、行为变化、影响模块、验证命令和限制。破坏性变化必须说明当前协议、状态库、配置或 CLI 的影响。不要把 `bin/`、`SWARM_HOME`、SQLite 状态、模型日志或真实项目提交进仓库。

提交应尽量保持单一目的。维护者会优先审查授权、路径隔离、幂等、恢复和证据完整性，再审查交互和文档。
