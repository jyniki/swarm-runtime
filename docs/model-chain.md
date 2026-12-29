# 原生模型路由与交付验收

Runtime 独立处理本地判档、生成和证据。工作台只提交授权的目标，模型服务的密钥由执行节点管理。未配置模型时，可以先运行[无需模型账号的 Demo](../README.md#五分钟试用)。

## 配置服务地址和模型

在项目外的新实例中执行 `swarmctl init --project /absolute/path/to/demo --name sample`。将下面的对象放入生成的 `config.json` 的 `providers` 字段，替换示例地址和模型；不要替换整份配置。保留 `provider_profile: native` 和由初始化生成的 Agent 适配器绑定。URL 使用 HTTPS，或回环 HTTP，路径为 `/v1`（DeepSeek Messages 使用 `/anthropic`），不得包含凭据、查询或片段。

```json
{
  "controller": "https://controller.example/v1",
  "worker": "https://worker.example/v1",
  "controller_model": "your-provider/your-controller-model",
  "controller_protocol": "responses",
  "worker_protocol": "chat/completions",
  "worker_model": "your-provider/your-worker-model"
}
```

Studio 新建本机项目时，可从本机候选选择、手填地址和模型，或把上面的六字段对象单独保存到项目外的 `providers.json`。使用 `studio setup` 时选择空的实例目录，不要先运行 `init`。例如为已提交的 Go 示例项目预览执行授权：

```sh
swarmctl studio setup --project /absolute/path/to/demo --name sample \
  --providers /absolute/path/to/providers.json --control --check go-test
```

核对 `control=true`、`check=go-test`、基线与模型，再用原参数追加 `--confirm <fingerprint>` 启动，以预览返回的指纹替换占位符。只读访问须同时去掉 `--control` 和 `--check go-test`。也可将 `--providers` 替换为 `--controller-url`、`--worker-url`、`--controller-model`、`--worker-model`、`--controller-protocol` 和 `--worker-protocol` 六个参数。两种输入不能混用。端点、协议或模型变化需要重新预览；已有实例不自动迁移。

总控 `controller_protocol` 固定为 `responses`。`worker_protocol` 可独立指定：

| 协议 | Base URL 示例 | 请求路径 |
|---|---|---|
| `responses` | `https://example.com/v1` | `/v1/responses` |
| `chat/completions` | `https://api.deepseek.com/v1` | `/v1/chat/completions` |
| `messages` | `https://api.deepseek.com/anthropic` | `/anthropic/v1/messages` |

Messages 仅支持 `deepseek/` 模型，允许回环测试服务。手填模型 ID，目录返回 `unsupported`，不请求 `/models`。Jcode 的原生客户端会限制本地模型名；Runtime 在隔离回环连接上为 Messages 使用 `claude-sonnet-4-5`，为非 GPT 的 Responses 使用 `gpt-5.5` 作为传输别名。别名只选择客户端编解码方式，不能改写供应商绑定。实际请求只发送选定的模型 ID，回执按真实模型和协议核对。供应商密钥只交给 Runtime，Jcode 仅持有临时回环凭据。更改协议要重建配置，不自动切换服务或协议。

模型名格式为 `provider/id`，最多 128 个 ASCII 字符。允许多段 ID，每段以字母或数字开头，后续可含字母、数字和 `._:-`。`group` 和 `unknown` 前缀（不区分大小写）与完整 ID `unknown` 保留。请求去掉第一段，例如 `gateway/team/code:2` 发出 `team/code:2`。正式任务和单次生成检查都只接受回执中的完整模型名 `gateway/team/code:2` 或实际发送的模型 ID `team/code:2`，不接受 `other/team/code:2` 或 `code:2`。下表为示例，所选模型必须支持相应的接口和下方档位。配置检查不验证上游能力。

新实例的六项初始值均为空，健康检查中两端的 `provider`、`model` 和 `protocol` 均为 `unknown`。发起模型任务的总控须完成配置；默认[集中接入](dual-node.md#模型接入方式)的远端 Worker 保留六项空值。含外部分类服务的配置不接受，不自动迁移。确认配置后，Run 固定策略指纹和 Worker 模型，远程回执逐条核验，结果不明时先取原回执。

| 用途 | 环境变量 | 追加路径 | 请求模型 |
| --- | --- | --- | --- |
| Codex 规划、评审、侧问 | `SWARM_CONTROLLER_KEY` | `/responses` | 实例显式选择的总控模型 |
| Jcode 并行任务 | `SWARM_WORKER_KEY` | `/responses`、`/chat/completions` 或 `/v1/messages` | 实例显式选择的执行模型 |

若同一网关支持表内全部模型和接口，两个地址可以相同。在 Studio 中可选共用地址，同址时还可单独勾选共用密钥。默认情况下，命令行只读表中的两个变量，不会自动借用其他用途的密钥。不要把它们放入端点文件、仓库或命令参数。各远端 Go 节点[独立配置变量来源](dual-node.md#每台机器独立选择官方变量)。Python 节点仅支持登记的只读动作。

### 原生 CLI 选择官方变量

如果系统已经配置 `OPENAI_API_KEY` 或 `DEEPSEEK_API_KEY`，可以按通道明确选择来源，无需复制密钥。例如两个通道使用 DeepSeek 官方 `/v1` 地址和 `deepseek/` 模型时：

```sh
swarmctl route-check --controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY
swarmctl doctor --controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY
swarmctl serve --controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY
```

参数只接受变量名。`OPENAI_API_KEY` 要求 `https://api.openai.com/v1` 和 `openai/` 模型，`DEEPSEEK_API_KEY` 要求 `https://api.deepseek.com/v1`（Messages 为 `/anthropic`）和 `deepseek/` 模型。地址允许一个尾斜线。可只选择其中一端，另一端使用表中的通道变量。显式选择后两端都须通过预检，缺失、格式无效、地址或模型不符均拒绝启动，不尝试其他来源。自定义服务只用通道变量。

选择只在本次进程有效。重启时重复提供相同选项；如有 `OWNER GENERATION`，放在选项之后。不会写入配置文件，也不改变路由指纹。`studio setup`、`studio restore`、单次生成、目录查询和远端节点的密钥仍由各自启动环境提供。

## 创建实例前查询模型

创建实例前可单独验证生成，无需 Git 项目或另一端的配置。先核对目标地址与模型，将服务商 API Key 放入所选通道的进程环境变量 `SWARM_CONTROLLER_KEY` 或 `SWARM_WORKER_KEY`。下列两条命令任选一条，替换示例地址和模型后再执行：

```sh
swarmctl studio test-model controller https://example.com/v1 api/planner responses CLIENT_UUID --confirm
swarmctl studio test-model worker https://example.com/v1 api/editor chat/completions CLIENT_UUID --confirm
```

每次确认前用 `python3 -c 'import uuid; print(uuid.uuid4())'` 生成一个新的小写 UUIDv4，记下编号并替换 `CLIENT_UUID`。Studio 自动生成。Runtime 将编号写入 `X-Client-Request-Id` 请求头和本机回执 `client_request_id`。服务商不一定记录这个头；它不是服务商返回的请求编号、幂等键或处理凭证。超时后可结合 UTC 时间和模型查询服务日志，不要凭编号重发。

`--confirm` 表示授权向该地址发送一次 `Reply with exactly OK.`，最多 64 个输出 token，可能消耗额度。总控使用 Responses，执行端使用选定的协议。仅取第一个斜线后的模型 ID，不读取项目或登录会话，不创建实例，不自动重试。命令成功退出表示已返回检查回执，只有 `status: generated` 表示指定模型返回预期短回复。正式启动和派工仍要求两端配置。

单次生成检查的等待上限为 12 秒，适用于创建前和运行中的实例；目录查询仍为 7 秒。上层取消或更短的截止时间优先。`timeout` 或 `unknown` 不能证明服务商没有处理请求，请先核对服务端记录。单次测试不能替代完整交付验收。

若生成服务在 HTTP 200、400、402 或 422 的 `error.code` 或 `error.type` 中明确报告额度或限流，单次检查会按任务执行的规则分类。冲突的额度和限流证据记为 `limit_unspecified`。仅有 HTTP 402 或错误消息文字不足以确认额度耗尽，结果为 `unknown`。没有明确限制信息时 400 和 422 仍为 `rejected`；401、403 优先报告认证与权限问题。

在本机明确核对服务地址后，可用 `swarmctl studio list-models controller https://example.com/v1` 或把 `controller` 换成 `worker`。请用实际服务地址替换示例。命令只使用所选通道对应环境变量中的模型服务 API Key，一次 GET 请求访问该地址的 `/models`，不跟随跳转、不带项目内容、不创建实例、不生成回复。命令不读取 CLI 登录状态，不接受命令行密钥。不要把密钥放进地址。

`status: ok` 时 `models` 为可选上游 ID，不带 Runtime 的本地前缀。列表去重排序，最多 2048 项。`filtered: true` 表示有条目被过滤或达到上限。Studio 在写入配置时给 ID 加上本地服务前缀，例如通用网关返回 `vendor/code`，保存为 `api/vendor/code`，实际发送 `vendor/code`。目录不支持或未列出时仍可手填；查询成功不代表模型支持对应的生成接口。已有实例的 `studio catalog` 仍只核对原有绑定，不列出其他模型。

## 预检诊断与冷启动复验

独立 API Key 限 1–16384 个可打印且不含空格的 ASCII 字符。Runtime、Studio 和 Demo 会拒绝已知占位值、以 `eyJ` 开头（不区分大小写）或以点分隔成至少三段非空内容的值。这是一项保守的本地筛选，可能拒绝形状相同的服务商 Key。`invalid_key` 不代表供应商拒绝请求，`ok` 也不保证可用或有额度。双通道检查中任一端未通过均不会派工；单通道测试只检查指定的一端。

`swarmctl agent-status` 可在创建项目之前单独运行。它在根目录使用精简环境调用 `codex login status` 和 `jcode auth status --json`，每条命令限时 4 秒。只报告 `codex` 登录状态和 `jcode_deepseek` 配置状态；其他提供商已配置不代表 DeepSeek 已配置。缺少工具返回 `missing`，无法识别、超时或输出超限返回 `unknown`。命令成功退出仅表示返回了报告。

Jcode 的 DeepSeek 条目为 `available` 或 `configured` 且总状态 `any_available` 为真时，报告为 `configured`。仅在终端设置 `DEEPSEEK_API_KEY` 时，精简环境可能报告 `not_configured`。此检查不向子进程转交服务密钥，也不能判断 Swarm 实例的模型请求是否会成功。

结果与终端中自定义环境变量下的状态可能不同。不转交 Swarm 密钥，不导入 CLI 账户，也不创建实例或发起推理。使用 `doctor` 检查实例配置，模型能否执行仍须以真实任务为准。

在与服务相同的 `SWARM_HOME` 和环境中运行 `swarmctl route-check`，再运行 `swarmctl doctor` 检查工具。`route_checks` 顺序是 `controller`、`worker`，逐项返回 `ok`、`missing_endpoint`、`invalid_endpoint`、`missing_key`（未提供）或 `invalid_key`（本地格式不接受或官方来源与目标不符，详见 `route_error`）。`provider_version` 为 `native/7`。配置通过会生成策略指纹；已有 Run 不接受策略漂移。

`route-check` 和 `doctor`都不调用模型。`route_available=true` 不能证明密钥有效、账户有额度或供应商提供对应模型。准备好[项目检查](../README.md#交付验证和证据)再启动 `swarmctl serve`。

本机 Swarm Studio 还能在项目、实例启动标识、程序、授权和策略均核对后，由用户主动运行 `swarmctl studio catalog INSTANCE BINDING BOOT_ID`。运行中的 Studio 服务使用其原环境向每个唯一地址的 `/models` 发起认证 GET。未授权或只读请求不执行目录核验；该操作不进入任务引擎、不发送任务内容，不发出推理请求。输出仅含两个角色、模型名和目录状态，不含 URL、密钥、模型目录原文或响应正文。相同地址与凭据合并为一次请求，不同凭据分开。目录不支持、模型未列出、认证失败、无权限、429、重定向、超时与未知响应分别标记。它只能检查目录，不能确认推理能力、费用或额度。

### 请求计数

新建实例默认不设模型请求次数上限。`max_inference_requests` 与 Goal 的 `budget.max_requests` 均可选；省略或 `0` 表示该层不额外限制，负数无效。明确配置的实例限制仍是上界。Goal 继承实例默认值，累计之前 Run 的请求，追问在有限额度下须给执行留一次机会。已有配置中的正整数仍有效。测试脚本可单独设置小上限以复验停止行为。

次数达到显式上限与服务商返回 `quota_exhausted` 是两个独立原因。未设上限时，返工不因重复缺口或连续无进展自动终止；单次操作超时、用户取消、授权边界和未知结果核销仍然生效。

## 单独测试一次生成

仅限 `studio setup` 创建的、已配置双通道和控制权限的本机实例。保持原服务运行，在同一 `SWARM_HOME` 下使用该实例的 `instance`、`binding` 和当前 `boot_id`。先核对 `swarmctl studio providers INSTANCE BINDING` 的地址和模型，再按需选择一条命令。每次显式确认最多向选中的通道发出一个可能计费的请求。

```sh
swarmctl studio test-controller INSTANCE BINDING BOOT_ID CLIENT_UUID --confirm
swarmctl studio test-worker INSTANCE BINDING BOOT_ID CLIENT_UUID --confirm
```

按各自绑定的协议生成。复用原生模型与判档策略，只发固定文本 `Reply with exactly OK.`，非流式，最多 64 个输出 token。无项目、对话或工具内容，不写 Run，不自动重试，不跟随重定向。目录结果不影响能否单独测试。

`generated` 仅表示返回的模型 ID 与请求一致，且接口按预期完成并返回 `OK`。`model_mismatch` 表示返回的 ID 不一致（包括可能的版本别名），`rejected` 表示请求参数被拒绝，目录检查和单次生成的 HTTP 429 使用任务执行时相同的错误分类：`quota_exhausted` 表示额度耗尽，`rate_limited` 表示请求限流，`limit_unspecified` 表示未说明原因或证据冲突。仅根据结构化错误码判断，不从正文猜测原因，不回传原文，不自动重试。`unknown`、超时或未取得回执时，请求可能已被处理；先核对服务端记录。生成测试不证明工具调用、实际推理档位、剩余额度或完整交付。

## 每轮推理强度

运行时使用 [swarm/task-v2](internal-routing.md) 按任务范围、依赖、验收要求、修订和文本规模判档。任务内容不发送给额外分类服务，同轮工具续调沿用该决定。内置 ModelKit 按实例配置的模型前缀映射档位。Responses 使用 `reasoning.effort`，Chat Completions 使用 `reasoning_effort`，DeepSeek Messages 使用 `thinking.type=enabled` 和 `output_config.effort`。两者对同一模型和同一任务目标的映射一致。

| `target_effort` | `deepseek/` | `openai/` 和其他兼容服务 |
| --- | --- | --- |
| `low` | `low` | `low` |
| `medium` | `high` | `medium` |
| `high` | `high` | `high` |
| `max` | `max` | `xhigh` |

例如，两个通道都使用 `deepseek/` 模型时，`medium` 目标均发送 `high`。若配置为 `custom/deepseek-flash`，则按 `custom/` 的兼容规则发送 `medium`，不能根据 ID 片段猜测厂商。模型目录可见、`doctor` 的 `reasoning_levels` 和映射表仅说明候选与本地策略，不保证上游支持。模型拒绝请求时不换模、不降低档位重试。

## 校准和复核

`swarmctl calibrate controller` 或 `swarmctl calibrate worker` 默认只显示本地映射与有效缓存，不请求模型。显式追加 `--confirm` 才会消耗供应商额度。官方变量选择参数放在角色之前，例如 `swarmctl calibrate --worker-key-env DEEPSEEK_API_KEY worker --confirm`。

校准对每个不同的原生参数发一次非流式短文本请求（固定要求回复 OK，输出上限 64 Token，每次 12 秒）。相同映射合并，首个失败即停，其余为 `untested`。`generated` 只说明这次按指定参数完成了文本生成；不保证流式、工具调用或内部档位。`effort_unsupported` 仅用于 HTTP 400/422 明确返回 `unsupported_parameter` 且指向本协议推理参数。超时、无有效输出或其他拒绝不能推出档位不支持。

`$SWARM_HOME/calibration-{角色}.json` 保存 24 小时内的状态，核对实例、程序和能力版本、地址、模型、协议、映射与密钥来源，不存密钥或正文。同名变量换值后请显式重测。校准不调整路由，不后台重试。`source` 为 `local`、`probe` 或 `cache`。

`swarmctl evidence RUN_ID --summary` 按请求模型、协议、目标和发送档位统计调用、证据、异常、用量样本及其中的零值。组内按独立尝试计状态，工具续调不增加尝试，复用副本不重复统计。跨组不能相加推算任务总数。配置检查与交付摘要属于整个 Run，不能从请求成功或单个档位推导交付质量。

## 观测边界

用 `swarmctl evidence RUN_ID` 逐次查看 `calls`。`effort_reason` 是判档命中的规则。本机与远端每次生成前各计一次许可，判档不发请求。断线时计数可能高于到达服务商的请求数。

| 字段 | 含义 |
| --- | --- |
| `kind`、`agent`、`provider`、`protocol` | 通道、执行 Agent、供应商前缀和生成协议。 |
| `requested_model`、`sent_model`、`served_model` | 请求模型与已核实发送的模型使用完整限定名。无法核实发送时 `sent_model` 为 `unknown`。响应模型取自上游，可能是裸 ID；缺失或不符不能认定成功。 |
| `requested_effort`、`target_effort` | 客户端请求和任务目标。客户端传入档位不覆盖任务策略。 |
| `mapped_effort`、`sent_effort` | 模型映射结果与实际发送值。收到 HTTP 响应时两值必须相同。映射完成但无法核实发送时保留 `mapped_effort`，`sent_effort` 为 `unknown`。 |
| `reported_effort` | 来自 Responses 正文的 `reasoning.effort` 或 Chat 正文的 `reasoning_effort`，可能只是请求回显。未报告时为 `unknown`。 |
| `reasoning_tokens` | 从 Responses `usage.output_tokens_details.reasoning_tokens` 、Chat `usage.completion_tokens_details.reasoning_tokens` 或 Messages `usage.output_tokens_details.thinking_tokens` 采集的推理用量。明确报告 `0` 保留为零，未报告为 `null`。不据此推断档位。 |
| `effective_effort` | 仅采用下述有效响应头。正文、用量和模型映射均不能填充此字段。 |
| `evidence_source` | 依次为 `unsupported`（明确参数拒绝）、`conflict`（声明矛盾）、`confirmed`（有效服务响应头）、`reported`（正文声明）、`observed`（正推理用量）、`sent`（确认发送）或 `unknown`。显式零单独保留。 |
| `effort_issue` | `none`、`unsupported`、`conflicting_reports`、`invalid_report`、`invalid_usage` 或 `invalid_confirmation`。正文或响应头与发送值不同可直接由字段判断，此时来源为 `conflict`。 |

同一流中声明矛盾时该字段为 `unknown`。不合法或互相矛盾的推理用量记为 `null`。失败请求不保留声明和用量。缺失声明或观测到冲突时，保留能核实的证据，不因此重派。伪造或内部不一致的证据结构拒绝读取。费用缺失为 `null`。

### 服务报告的生效档位

`Swarm-Effective-Effort` 是供模型服务选择实现的 HTTP **响应头**，并非 OpenAI 或 DeepSeek 标准字段。它只表示所连服务的声明，不能独立证明供应商身份或内部执行。普通服务无需修改配置，不需要额外密钥。Runtime 不把响应正文的 `reasoning.effort`、`reasoning_effort`、用量或模型名当作生效证据。

仅当 HTTP 200、生成完成、响应 ID 非空、响应模型与发送模型匹配且响应头唯一时，才记录以下小写值之一：`none`、`minimal`、`low`、`medium`、`high`、`xhigh`、`max`、`ultra`、`persistent`。缺失、重复、逗号列表、其他值或失败时，Runtime 写入 `unknown`。JSON 与 SSE 使用同一规则。流式生成必须收到成功结束事件，后续错误会使报告失效。

`swarm/6` 要求每条模型调用完整包含上表字段，见[公开 Schema](swarm-6-schema.json)。工具续调沿用同一目标与发送档位，服务声明逐请求记录，可以不同。缺字段或矛盾的回执不能作为交付证据，不做旧格式转换。

## 正式模型验收前的故障检查

从源码根目录执行。第一组在临时 Git 仓库中使用模拟客户端和回环服务，对常规绑定和两个模型互换通道各跑 17 例，覆盖任务判档、模型映射和三类 429。第二组使用已安装的 Codex 和 Jcode 客户端，模型仍由回环服务模拟。

```sh
make build
python3 -B integrations/test_native_routes.py bin/swarmctl
```

```sh
python3 -B integrations/test_model_chain.py bin/swarmctl
python3 -B integrations/test_model_chain.py bin/swarmctl --repair
python3 -B integrations/test_model_chain.py bin/swarmctl --gateway-faults
```

正常链路核对 1 个 Run、2 个 Worker、1 次集成、4 轮内建判档、6 次生成、检查回执、交付哈希和原检出干净。返工专项注入一次评审拒绝，核对只复用输入未变的任务并重新验证。故障专项覆盖总控、Worker、评审服务失败，模型错配及连接中断。

## 额度与限流对照

执行 `python3 -B integrations/test_model_chain.py bin/swarmctl --limit-faults`。两次模拟 429 都应只尝试一次。`swarmctl inspect RUN_ID` 中 `model_failure=quota_exhausted` 表示额度耗尽，`rate_limited` 表示限流；原因不确定时记录 `limit_unspecified`。`responses_required` 表示需核对总控账户的 Responses 工具调用能力。

执行 `python3 -B integrations/test_model_chain.py bin/swarmctl --worker-quota`。两个本机 Jcode Worker 都发出首个请求后，回环服务向其中一个返回额度耗尽，另一个收到工具调用。预期上游只有 3 次请求（规划 1 次、Worker 各 1 次）。工具续调在本机被拒绝，不占用额外请求或返工次数。Run 停在 `blocked`，`blocking_attempt` 指向收到额度错误的 Worker，无集成或交付。

停止范围是当前 Run 的本机与远端 Jcode 请求。远端经同一 SSH 通道逐次申请，协调器收到明确额度信号后拒绝后续申请。已获准的请求可能继续完成；不会停用其他 Run。限流、未说明原因的 429、401 和 403 不触发并行额度停止。若有结果未知的操作，仍须先核销。

HTTP 200 的流式响应也可能在中途报告额度耗尽。Runtime 按完整 SSE 事件读取结构化错误，支持 `text/event-stream` 的大小写变体和参数、流开头的 UTF-8 BOM，以及 LF、CRLF 和 CR 换行。未收到空行结束的事件不作为额度证据。已确认的额度错误会在转发前停止同一 Run 的后续请求，不向客户端转发这条错误的原文。

## 真实模型验收前的离线预检

从 Runtime 源码根目录运行，默认检查 `bin/swarmctl`，也可用 `--bin` 指定自己已核验的程序。普通用户试用离线 Demo 无需配置供应商。

```sh
make build
python3 -B integrations/live.py --preflight
python3 -B integrations/live.py --preflight --entry studio --studio-dir /path/to/swarm-studio
```

已有 Studio 配置时，在「确认项目与权限」选择「导出连接配置…」，将文件存入项目外的空文件夹。用绝对路径指定导出的文件，不必再复制到默认位置：

```sh
python3 -B integrations/live.py --preflight --providers "/absolute/path/to/providers.json"
```

`provider_source` 为 `explicit` 时只使用指定文件，文件缺失、指向软链或内容无效都不会回退。未提供 `--providers` 时为 `default`，读取 `~/.config/swarm/providers.json`。两种来源都不读取 Studio 钥匙串，密钥来自本次进程环境。`--entry studio` 指的是从 Studio 测试入口提交任务，与文件来源相互独立。

本地验收可像 Studio 一样按通道显式选择官方环境变量。以下示例假定总控和 Worker 都配置了 DeepSeek 官方地址与 `deepseek/` 模型。命令行只写变量名：

```sh
python3 -B integrations/live.py --preflight --providers /absolute/path/to/providers.json \
  --controller-key-env DEEPSEEK_API_KEY --worker-key-env DEEPSEEK_API_KEY
```

`key_sources` 列出两端变量名。允许 `OPENAI_API_KEY` 对应 `https://api.openai.com/v1` 与 `openai/`，`DEEPSEEK_API_KEY` 对应 `https://api.deepseek.com/v1`（Messages 为 `/anthropic`）与 `deepseek/`。地址允许一个尾斜线。使用官方变量时，执行命令须重复选择并提供 `--expect-policy`。预检和启动前都会核对地址与模型，缺失、无效或不匹配时停止。未选择的通道只读该通道的 `SWARM_CONTROLLER_KEY` 或 `SWARM_WORKER_KEY`，不会自动读取其他变量。隔离验收的选项不会改动独立服务的启动配置，服务进程使用[原生 CLI 选项](#原生-cli-选择官方变量)。

Multica 使用[独立工作区的预检和执行入口](multica.md#使用-studio-导出的配置)，可直接指定同一份 Studio 导出文件，无需先运行其他工作台。

预检不提交 Goal、不启动 Git、Codex、Jcode 或工作台，也不访问模型服务。仅在临时目录中初始化独立配置，以占位值运行 Runtime 的 `route-check`，退出后清理。不会使用或改写已有实例。报告不输出地址、模型名和密钥；用 `policy_fingerprint` 对照两次预检的路由配置，换密钥不会改变该值。

| 结果 | 如何处理 |
| --- | --- |
| `missing_tools` 非空 | 按列出的名称补齐命令。T3 还需要 `websocket-client`，Studio 需要 Swift 和含 `BridgeTests` 的源码目录。 |
| `providers: missing` | 检查 `--providers` 指定的文件或默认文件。不要放入项目或写入密钥。 |
| `providers: invalid` | 检查地址、模型、重复字段和权限。文件必须是当前用户持有的普通文件，最大 16 KiB，组和其他用户不可写。 |
| `providers: unchecked`、`runtime_mismatch` 或 `runtime_error` | 核对可执行文件与 `swarm/6`、`native/7`、`swarm/task-v2`，重新构建后复查。 |
| `missing_keys` 非空 | 只在执行主机进程环境中设置列出的变量。 |
| `invalid_keys` 非空 | 已提供但格式不符合上述要求。检查指定通道的服务商 API Key，不使用登录令牌或占位值。 |
| `policy_matches: false` | 路由指纹不符或无法检查。重新核对地址和模型再预检。不会启动任务。 |

`ready=true`、退出码 0 仅表示本机输入齐备，不验证认证、网络、可用额度或模型能力。检查失败返回 1；参数错误返回 2。`--preflight` 不接受 `--output`，也不会自动进入真实执行。

## 显式使用真实上游的隔离测试

确认有权使用两个服务后，才可运行 `python3 -B integrations/live.py --execute --output /new/evidence`。输出目录必须未使用。命令会重新预检，先运行本机模拟检查，再在临时 Git Demo 上执行一次可能消耗额度的任务。执行前核对本次预检与实际程序、路由指纹，发生变化则停止。预检报告中的 `runs`、`model_requests` 仅指预检阶段；实际结果查看 `evidence.json` 和退出码。

使用显式文件时，执行必须带上已核对的预检 `policy_fingerprint`。默认文件也可以用同一参数固定路由。指纹绑定地址、模型和策略，不绑定凭据、权限或请求上限。

```sh
python3 -B integrations/live.py --execute --providers "/absolute/path/to/providers.json" \
  --expect-policy "<policy_fingerprint>" --output /new/evidence
```

`evidence.json` 的 `models: configured` 表示执行使用了所选连接。`model_origin: unverified` 表示脚本不能判定端点背后是真实推理还是模拟响应。`verified_routes` 核对调用记录与策略，`verified` 核对交付结果，两者都不能证明模型来源。真实模型验收还需独立核对服务端调用记录；回环模拟单列。

任务只允许修改 `intervals.py`、`serialize.py`，保护 `verify.py`。默认 CLI、T3、Orca 和 Studio 最多 16 次生成请求；Studio 加 `--question` 最多 20 次，`--entry repair` 专项最多 28 次。单个 Run 最长 210 秒，不含构建和预检。Orca 使用模拟聊天身份。每个入口独立验收，[远端专项](stability-gate.md)另行执行。
