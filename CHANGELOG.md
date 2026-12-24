# Changelog

本文件记录当前 native Runtime 面向开源使用者的行为变化。旧实验和历史验收材料不属于当前产品入口，统一保存在 `docs/archive`。

## Unreleased

- **证据格式变化**：分类服务返回非 200 响应时，`inspect` 路由和 `evidence` 调用新增 `classifier_status`，生成 HTTP 状态保持 `0`。额度耗尽、限流和原因不明的 429 分别记录。严格解析回执的客户端须使用[当前 Schema](docs/swarm-4-schema.json)。
- **本机接入**：`swarmctl agent-status` 单独报告 Codex 登录状态和 Jcode 的 DeepSeek 配置，不验证推理能力。`swarmctl studio providers INSTANCE BINDING` 在补填密钥前核对原项目和实例，只返回绑定信息与服务地址。
- **本机服务目录检查**：用户主动运行 `swarmctl studio catalog INSTANCE BINDING BOOT_ID` 后，已核对授权的运行中 Studio 服务才访问已配对服务的模型目录。请求不带目标、对话、文件或项目路径，不派发任务、不跟随重定向；回执按角色列目录状态，不包含服务地址、认证值或上游原始错误正文。
- **安装与发行**：Python 低于 3.11 时，在安装和发行检查写入目录前给出提示。
- **原生模型路由**：Runtime 只接受 `provider_profile=native`、`provider_version=native/2` 和 Controller、Worker、Classifier 三个显式服务地址及对应模型名（可共用同一网关）。旧 Provider、旧网关字段和旧配置直接拒绝，不做迁移或回退。
- **固定职责**：Codex 负责 `group/swarm-controller`，Jcode 负责 `group/swarm-worker`；分类器只决定当前任务的推理强度。请求模型、分类建议、实际模型、有效档位和费用分别记录，未知值不推断。
- **Fail-closed 路由**：分类超时、空值、非法响应、服务失败或端点检查失败时，不发送生成请求，也不跨模型重试。
- **原生诊断**：`swarmctl route-check` 只检查端点和密钥配置，不发送模型请求；`swarmctl doctor` 额外检查本机工具、项目基线和公开路由证据。
- **Provider 配置**：Studio 和 CLI 只接受项目外的六字段 JSON 文件或三个显式端点与对应模型名。文件拒绝软链、重复键、额外字段、非 HTTPS（回环除外）、用户信息、查询和片段；密钥只从 Runtime 进程环境读取。
- **公共协议**：公开输出固定为 `swarm/4`，诊断中的 `route_checks` 顺序为 `classifier`、`controller`、`worker`。协议或 Provider 版本不匹配时只返回诊断，不读写业务项目、不派工。
- **平台包安装**：macOS arm64 和 Linux amd64 归档附带安装器、校验清单和双语安装指南。安装、卸载及同版恢复都拒绝覆盖其他版本或软链目标。
- **工作台边界**：Orca、T3、Multica 和 Swarm Studio 是平级入口，共享 Runtime 的状态、证据和交付判定，不各自维护调度器或路由配置。

## 迁移边界

当前版本只支持全新安装和同版本恢复。旧 Provider 或旧网关配置不会被读取、转换或兼容；历史材料仅供审计，不得作为当前验收证据。
