# Support

## 使用问题

先查看：

- [README](README.md)
- [当前发布记录](docs/release-3.md)
- [操作接口](docs/operations.md)
- [模型链和预检](docs/model-chain.md)
- [对话、回执与审阅契约](docs/turns.md)

可复现的缺陷请使用 GitHub Issue，并提供版本、平台、最小自建 Demo、命令和脱敏日志。不要附上 Token、真实项目文件、完整路径或原始模型上下文。

## 适配器问题

Studio、Orca、T3 和 Multica 是平级接入端。先确认 Runtime 版本、协议 `swarm/3`、实例身份和授权能力，再分别报告适配器问题。工作台不应直读 SQLite 或自行派工。

## 不适合公开讨论的内容

安全漏洞、凭据泄露、真实项目数据和远程节点细节请按 [`SECURITY.md`](SECURITY.md) 私下报告。
