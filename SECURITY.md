# Security Policy

## 支持范围

当前只支持公开仓库 `main` 上标记的最新版本。开发版和历史 `swarm/2` 样本不提供兼容性承诺。Runtime 在协议、配置、状态库或授权不匹配时应拒绝业务访问。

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
