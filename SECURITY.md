# Security Policy

## 支持范围

本分支只接受 `swarm/6`，支持全新安装与同版恢复。协议、配置、状态库、证据格式、会话绑定或授权不匹配时拒绝业务访问，不迁移旧数据。报告开发候选问题时请注明完整提交。

## 报告安全问题

不要在公开 Issue 中发布 Token、项目路径、模型请求、服务器地址或可利用细节。优先使用 GitHub 的 [Private vulnerability reporting](https://github.com/jyniki/swarm-runtime/security/advisories/new)。如果该入口不可用，请联系仓库维护者 `@jyniki`，并只提供复现所需的最小信息。

报告请包含：

- 受影响的提交、版本和运行平台
- 最小复现步骤
- 预期与实际行为
- 是否涉及凭据、项目数据、路径越界、远程节点或任意命令执行
- 可行的修复或缓解措施

请给维护者合理时间完成确认、修复和发布，再公开技术细节。修复会在变更日志中记录影响范围、修复版本和升级要求。

## 安全边界

Swarm Runtime 不是操作系统级沙箱。文件范围、项目授权和可信检查不能替代宿主机权限隔离。请使用独立用户、最小权限、独立 `SWARM_HOME` 和自建 Demo 验证新配置。不要把管理 Token 交给 Studio、渲染层或模型提示。

## 威胁模型与验证

保护对象是项目内容、授权令牌、执行权限、运行账本与交付证据。信任运行服务的本机账户、已配置的检查程序、受控节点和已核实的网关。工作台请求、模型输出、文件路径、网络响应和过期回执都需要单独核对。协议版本、实例标识、项目名和提交哈希都不能替代授权。

|边界与失败场景|处理方式|可复验入口|
|---|---|---|
|浏览器请求回环服务、重复认证头或错实例|拒绝 Origin、歧义认证头和不匹配的协议、实例；受限令牌按客户端与授权项目检查|`go test ./internal/auth`、`integrations/test_contract.py`|
|旧客户端重放缓存、会话目录被移到其他项目|先核对本地会话的版本、实例与环境范围，再握手。无效记录不回放、不改写|`TestACPRejectsUnboundTranscriptsBeforeReplay`|
|请求已提交但回包丢失|按原键读回执并复核目标，未知时保留未决状态；重连不产生新命令|`TestACPRecoverCommittedCommandAfterLostResponse`、`TestOriginalReceiptAfterRestart`|
|项目软链或 HEAD 漂移、过期审批|重新验证授权根、来源和基线；检查当前修订、代次、决策时效和可用动作|`integrations/test_contract.py`、`TestGoalGateIsolationAndExpiry`|
|适配器或模型绑定被替换|校验当前绑定与策略；不使用个人 CLI 默认值或备用模型|`TestRegistryDriftPreventsProviderIO`、`TestNodeAdapterContractRefused`|
|节点回执迟到、Git 候选被替换|核对原尝试、父提交、候选摘要与改动范围，禁止将候选直接并入用户分支|`TestCandidateChannelIsolation`、`integrations/candidate_channel.py`|
|历史补丁或交付目录被改写|按当前 Goal、修订、基线、补丁摘要与检查证据复核，人工验收独立记录|`TestReviewDeltaRevalidatesArchivedDelivery`、`integrations/test_contract.py`|

在隔离检出中运行 `make acceptance` 覆盖上表。测试使用临时仓库和本机传输，不能证明第三方宿主身份、远端系统权限或上游数据留存策略。Worktree 和 LayerFS 隔离文件改动，不阻止代码访问同账户的其他资源。不要在持有生产凭据的账户下运行不可信仓库、检查或 Agent。将发往模型的上下文视为外发数据。

发生异常时先停止受影响的派工，保留原实例、操作键、Run 和尝试 ID。查原回执与 Git 候选；无法确认副作用时不要新建请求或强制核销。令牌疑似暴露时由管理员隔离受影响服务、撤销受影响授权，核对访问范围后用独立实例恢复。只分享脱敏的诊断、构建版本与最小复现，不上传状态目录、会话文件或原始回执。
