# 本地候选与原生 Demo 配套包

`make release-check RELEASE_DIR=/new/output` 从当前提交构建，输出目录不得已存在。仅全新安装和同版本恢复，拒绝不匹配的状态、协议和证据。`preflight_only=true` 表示源码快照未经干净提交确认；即使为 false 也仅代表本机检查。包内 Demo 的 `integrations/studio_demo.py --bin <swarmctl>` 可供独立 Studio 连接。只在隔离目录运行，退出时清理。

在输出目录用 `shasum -a 256 -c SHA256SUMS`（Linux 可用 `sha256sum -c SHA256SUMS`）检查两个二进制、两份 CycloneDX 清单、三个包和 `local-check.json`。摘要用于核对文件一致性。实际执行平台见 `unpacked_smoke_host`，`cross_compiled_only` 仅做了交叉编译和包内容检查。`package_members` 列出每个包的完整清单。

|文件|用途|
|---|---|
|`swarm-runtime-darwin-arm64.tar.gz` 或 `swarm-runtime-linux-amd64.tar.gz`|选本机平台。解压得到 `swarm-runtime/bin/swarmctl` 和 `swarm`、`swarmd`、`swarm-mcp` 三个相对链接。|
|`swarmctl-平台.cdx.json`|从每个成品的 Go build info 提取实际链接的模块及 Go 标准库版本；元数据绑定对应二进制的 SHA-256。未包含外部安装的 Agent、网关及宿主。|
|`swarm-native-demo.tar.gz`|配合同批次运行包。含 Studio 合成启动器、本文、合成区间应用及其验证程序、Orca 安装脚本和专属 MCP 入口、Bot 卡片、Multica Profile、[独立取消确认工具](multica.md)及 `integrations/workbench.py` 命令行桥接。T3 的 ACP 入口已内置于二进制。|
|`swarmctl-darwin-arm64`、`swarmctl-linux-amd64`|与相应运行包内的 `swarmctl` 内容一致；保留给已有脚本。|

## 在独立目录试运行

准备 Git、Python 3.11+。在已核对摘要的输出目录执行下列示例。Linux 改用 `swarm-runtime-linux-amd64.tar.gz`。两份包须来自同一构建。

```sh
trial=$(mktemp -d)
tar -xzf swarm-runtime-darwin-arm64.tar.gz -C "$trial"
tar -xzf swarm-native-demo.tar.gz -C "$trial"
"$trial/swarm-runtime/bin/swarmctl" version
python3 -B "$trial/swarm-native-demo/integrations/quickstart.py" \
  --bin "$trial/swarm-runtime/bin/swarmctl" --output "$trial/result"
git -C "$trial/result" apply delivery.patch
python3 -B "$trial/result/verify.py"
```

CLI Demo 使用合成任务，不请求模型。应得到 `[1, 2, 1]` 和 `3 checks passed`。`result/evidence.json` 中的 `delivery_hash` 是 `delivery.patch` 的 SHA-256。输出路径已存在时直接拒绝，服务及私有状态在退出时清理。

需要另试 Orca 时，再执行：

```sh
python3 -B "$trial/swarm-native-demo/integrations/orca/install_demo.py" \
  --root "$trial/pilot" --bin "$trial/swarm-runtime/bin/swarmctl"
```

安装脚本只在新建的 `pilot` 目录准备合成 Git 仓库、私有配置、状态及工具，不改工作台。将其输出的绝对路径作为单独测试 Bot 的 stdio 命令。按 `examples/swarm-demo/ORCA-BOT.md` 选择固定动作试点方式。直接使用命令时需要显式代号；传入 `--native-bot` 使用宿主身份时禁止传 `conversation`。安装目录含运行时生成的令牌及回执，不应作为发布包分发。

`workbench.py` 只查询已绑定的原生 Demo 会话，不会自动选中上述 Demo。使用前显式指定 `SWARMCTL`、`SWARM_HOME`、`SWARM_ADDR` 及测试工作台环境；查看参数可执行 `python3 -B "$trial/swarm-native-demo/integrations/workbench.py" --help`。

T3 使用 `swarm acp --demo`，连接单独配置的 Demo 协调器；Orca 默认按需启停自己的 Demo 服务，不能据此推断三端共享。`integrations/multica/profile.py` 是受限适配器，需隔离的 Multica 实例提供工作区、任务绑定和本机 `adapter.json`，包内不带任何账号和运行配置。可用 `python3 -B "$trial/swarm-native-demo/integrations/multica/profile.py" models` 确认返回 `swarm/demo`。真实宿主联验需在对应源码树中另行执行。
