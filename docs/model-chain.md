# 原生模型路由与交付验收

Runtime 独立处理分类、生成和证据。工作台只提交授权的目标，模型服务的密钥由执行节点管理。未配置模型时，可以先运行[无需模型账号的 Demo](../README.md#五分钟试用)。

## 配置服务地址和模型

在项目外的新实例中执行 `swarmctl init --project /absolute/path/to/demo --name sample`。将下面的对象放入生成的 `config.json` 的 `providers` 字段，替换示例地址和模型；不要替换整份配置。保留 `provider_profile: native` 和两个固定的组名。URL 使用 HTTPS，或回环 HTTP，路径为 `/v1`，不得包含凭据、查询或片段。

```json
{
  "controller": "https://controller.example/v1",
  "worker": "https://worker.example/v1",
  "classifier": "https://classifier.example/v1",
  "controller_model": "your-provider/your-controller-model",
  "worker_model": "your-provider/your-worker-model",
  "classifier_model": "your-provider/your-classifier-model"
}
```

Studio 新建本机项目时，可从本机候选选择、手填地址和模型，或把上面的六字段对象单独保存到项目外的 `providers.json`。命令行使用 `swarmctl studio setup --project /absolute/path/to/demo --name sample --providers /absolute/path/to/providers.json`，也可以同时传 `--controller-url`、`--worker-url`、`--classifier-url`、`--controller-model`、`--worker-model` 和 `--classifier-model`。两种输入不能混用。核对预览后带相同参数和 `--confirm` 指纹确认。端点或模型变化需要重新预览；已有实例不自动迁移。

模型名格式为 `provider/id`，最多 128 个 ASCII 字符。允许多段 ID，每段以字母或数字开头，后续可含字母、数字和 `._:-`。`group` 前缀（不区分大小写）与 ID `unknown` 保留。请求去掉第一段，例如 `gateway/team/code:2` 发出 `team/code:2`。生成回执必须匹配完整名称或请求 ID。下表为示例，所选模型必须支持相应的接口和下方档位。配置检查不验证上游能力。

新实例的六项初始值均为空，健康检查的三个模型值均为 `unknown`。未配置时只可执行无需模型的任务。旧三字段配置不接受，不自动迁移。确认配置后，Run 固定策略指纹和 Worker 模型，远程回执逐条核验，结果不明时先取原回执。

| 用途 | 环境变量 | 追加路径 | 请求模型 |
| --- | --- | --- | --- |
| 每轮任务判档 | `SWARM_CLASSIFIER_KEY` | `/chat/completions` | 实例显式选择的分类模型 |
| Codex 规划、评审、侧问 | `SWARM_CONTROLLER_KEY` | `/responses` | 实例显式选择的总控模型 |
| Jcode 并行任务 | `SWARM_WORKER_KEY` | `/chat/completions` | 实例显式选择的执行模型 |

若同一网关支持表内全部模型和接口，三个地址可以相同。在 Studio 中可选共用地址，同址时还可单独勾选共用密钥。命令行仍需明确提供三个环境变量，不会自动借用其他用途的密钥。不要把它们放入端点文件、仓库或命令参数。各远端 Go 节点独立配置。Python 节点仅支持登记的只读动作。

## 预检诊断与冷启动复验

`swarmctl agent-status` 可在创建项目之前单独运行。它在根目录使用精简环境调用 `codex login status` 和 `jcode auth status --json`，每条命令限时 4 秒。只报告 `codex` 登录状态和 `jcode_deepseek` 配置状态；其他提供商已配置不代表 DeepSeek 已配置。缺少工具返回 `missing`，无法识别、超时或输出超限返回 `unknown`。命令成功退出仅表示返回了报告。

Jcode 的 DeepSeek 条目为 `available` 或 `configured` 且总状态 `any_available` 为真时，报告为 `configured`。仅在终端设置 `DEEPSEEK_API_KEY` 时，精简环境可能报告 `not_configured`。此检查不向子进程转交服务密钥，也不能判断 Swarm 实例的模型请求是否会成功。

结果与终端中自定义环境变量下的状态可能不同。不转交 Swarm 密钥，不导入 CLI 账户，也不创建实例或发起推理。使用 `doctor` 检查实例配置，模型能否执行仍须以真实任务为准。

在与服务相同的 `SWARM_HOME` 和环境中运行 `swarmctl route-check`，再运行 `swarmctl doctor` 检查工具。`route_checks` 顺序是 `classifier`、`controller`、`worker`，逐项返回 `ok`、`missing_endpoint`、`invalid_endpoint` 或 `missing_key`。`provider_version` 为 `native/2`。配置通过会生成策略指纹；已有 Run 不接受策略漂移。

本机 Swarm Studio 还能在项目、实例启动标识、程序、授权和策略均核对后，由用户主动运行 `swarmctl studio catalog INSTANCE BINDING BOOT_ID`。运行中的 Studio 服务使用其原环境向每个唯一地址的 `/models` 发起认证 GET。未授权或读写请求不执行目录核验；该操作不进入任务引擎、不发送任务内容，不发出分类或生成请求。输出仅含三个角色、模型名和目录状态，不含 URL、密钥、模型目录原文或响应正文。相同地址与凭据合并为一次请求，不同凭据分开。目录不支持、模型未列出、认证失败、无权限、429、重定向、超时与未知响应分别标记。它只能检查目录，不能确认推理能力、费用或额度。

两条命令都不调用模型。`route_available=true` 不能证明密钥有效、账户有额度或供应商提供对应模型。准备好[项目检查](../README.md#交付验证和证据)再启动 `swarmctl serve`。

## 每轮推理强度

分类器只接收当前任务描述，不接收生成请求里的完整对话、仓库快照或工具输出。规划、评审、每个 Worker 任务和侧问独立分类；同一轮的工具续调复用首个决定。`choices[0].message.content` 必须是单个数字字符串。分类失败、超时或格式不符时，本轮不发生成请求。不会切换模型重试。

| 分类结果 | 建议档位 | Controller 出口 | Worker 出口 |
| --- | --- | --- | --- |
| `1` | low | low | low |
| `2` | medium | medium | high |
| `3` | high | high | high |
| `4` | xhigh | xhigh | max |

## 观测边界

分类服务返回非 200 HTTP 响应时，`inspect` 的路由记录与 `evidence` 的调用记录保留 `classifier_status`。此时生成请求尚未发送，生成状态分别为 `status=0` 和 `http_status=0`，发送模型与档位为 `unknown`。分类服务的额度耗尽、限流及未明确原因的 429 分别记为 `quota_exhausted`、`rate_limited`、`limit_unspecified`。仅看 `model_failure` 不能确定受限的是哪个服务。用 `python3 -B integrations/test_native_routes.py bin/swarmctl` 在隔离回环中复验两条路径各三种 429。

`swarmctl evidence RUN_ID` 的 `requested_effort`、`target_effort`、`sent_effort` 分别记录客户端请求、分类建议和实际发送档位。`sent_model` 使用供应商限定名，`served_model` 只取生成响应，缺失或不符不能认定成功。不要从请求推断 `effective_effort` 或费用；无回执分别为 `unknown` 和 `null`。首轮预留分类和生成两次请求，工具续调每次预留一次。预留数不等于实际生成次数。

## 正式模型验收前的故障检查

从源码根目录执行。第一组在临时 Git 仓库中使用模拟客户端和回环服务，覆盖两条路径各四档正常分类及 503、空值、越界、非法文本共 16 例。第二组使用已安装的 Codex 和 Jcode 客户端，模型仍由回环服务模拟。

```sh
make build
python3 -B integrations/test_native_routes.py bin/swarmctl
```

```sh
python3 -B integrations/test_model_chain.py bin/swarmctl
python3 -B integrations/test_model_chain.py bin/swarmctl --repair
python3 -B integrations/test_model_chain.py bin/swarmctl --gateway-faults
```

正常链路核对 1 个 Run、2 个 Worker、1 次集成、4 轮分类、6 次生成、检查回执、交付哈希和原检出干净。返工专项注入一次评审拒绝，核对只复用输入未变的任务并重新验证。故障专项覆盖分类超时、三个阶段的分类失败、分类连接中断及两条生成路径不可用。

## 总控额度与限流对照

执行 `python3 -B integrations/test_model_chain.py bin/swarmctl --limit-faults`。两次模拟 429 都应只尝试一次。`swarmctl inspect RUN_ID` 中 `model_failure=quota_exhausted` 表示额度耗尽，`rate_limited` 表示限流；原因不确定时记录 `limit_unspecified`。`classification_failed` 表示该轮未生成，先核对分类服务。`responses_required` 表示需核对总控账户的 Responses 工具调用能力。

## 显式使用真实上游的隔离测试

仅在有授权且具备可用模型环境时运行。将六字段配置对象保存到各主机自己的 `~/.config/swarm/providers.json`，由当前用户持有，组和其他用户不可写，密钥仍来自本机进程环境。使用全新的输出目录：`python3 -B integrations/live.py --execute --output /new/evidence`。脚本先做本机模拟检查，再使用独立 Demo。分别保留模型实测、各工作台和[远端专项](stability-gate.md)的回执，不把模拟结果算成实测。
