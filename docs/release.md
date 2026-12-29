# 本地候选与原生 Demo 配套包

`make release-check RELEASE_DIR=/new/output` 从当前提交构建，输出目录不得已存在。仅全新安装和同版本恢复，拒绝不匹配的状态、协议和证据。`preflight_only=true` 表示源码快照未经干净提交确认；即使为 false 也仅代表本机检查。包内 Demo 的 `integrations/studio_demo.py --bin <swarmctl>` 可供独立 Studio 连接。只在隔离目录运行，退出时清理。

在输出目录用 `shasum -a 256 -c SHA256SUMS`（Linux 可用 `sha256sum -c SHA256SUMS`）检查两个二进制、两份 CycloneDX 清单、三个包和 `local-check.json`。摘要用于核对文件一致性。实际执行平台见 `unpacked_smoke_host`，`cross_compiled_only` 仅做了交叉编译和包内容检查。`package_members` 列出每个包的完整清单。

|文件|用途|
|---|---|
|`swarm-runtime-darwin-arm64.tar.gz` 或 `swarm-runtime-linux-amd64.tar.gz`|选本机平台。解压得到 `swarm-runtime/bin/swarmctl` 和 `swarm`、`swarmd`、`swarm-mcp` 三个相对链接。|
|`swarmctl-平台.cdx.json`|从每个成品的 Go build info 提取实际链接的模块及 Go 标准库版本；元数据绑定对应二进制的 SHA-256。未包含外部安装的 Agent、网关及宿主。|
|`swarm-native-demo.tar.gz`|配合同批次运行包。含 Studio 合成启动器、本文、合成区间应用及其验证程序、Orca 安装脚本和专属 MCP 入口、Bot 卡片、Multica Profile、[独立取消确认工具](multica.md)及 `integrations/workbench.py` 命令行桥接。T3 的 ACP 入口已内置于二进制。|
|`swarmctl-darwin-arm64`、`swarmctl-linux-amd64`|与相应运行包内的 `swarmctl` 内容一致；保留给已有脚本。|

两份平台包分别附带项目 `LICENSE` 和 `THIRD_PARTY_NOTICES.txt`，Demo 包附带 `LICENSE`。分发程序时请一并保留相应平台的文件。裸程序用于比对和脚本调用，不单独作为分发包。CycloneDX 标注应用本身为 Apache-2.0，依赖适用各自的许可条款。

构建时对每个目标平台分别执行 `go list -deps`，与成品 build info 中的模块、版本和模块校验和对照。从相同版本 Go 工具链和已校验的离线模块缓存读取声明，保留 Go 自带的相关库及各模块根目录的许可、专利、作者和附加声明，包括 SQLite 与 libc 自带的第三方清单。上游声明可能涵盖其测试或可选组件；判断实际链接的 Go 模块请以平台 SBOM 为准。更新依赖时需复查额外条款和非标准路径。原生复验重新生成两份声明并逐字节核对，不接受缺件的旧归档。

## 从平台包安装

核对来源和归档摘要后，在解压出的 `swarm-runtime` 目录查看 `INSTALL.md`。无需编译，Python 3.11+ 可直接运行 `python3 -I -B install.py install --bin "$HOME/.local/opt/swarm/current-build/bin"`。`package.json` 记录目标平台和 `bin/swarmctl` 的 SHA-256，仅用于一致性检查。安装器不启动服务。

离线 Demo 无需模型。要运行真实任务，按同批平台包 `swarm-runtime/INSTALL.md` 的「模型任务前检查」配置两个服务：总控需要 Responses，执行端可选择 Responses、Chat Completions 或 DeepSeek Messages。运行 `swarmctl doctor` 和 `swarmctl route-check` 仅检查本机配置，不能证明上游可执行。

卸载前先停止相关服务，再在原包内以 `uninstall` 替代 `install` 子命令，明确传入相同的 `--bin`。仅解压试用的目录没有安装记录。

原生复验会在不提供外部构建工具的环境下安装、卸载、同版重装，逐一检查四个命令及相邻文件，再用重装后的程序运行合成 CLI Demo。跨平台归档必须分别在对应主机原生复验。

## 复验同一批成品

源码维护者可在另一台原生主机复验下载的整套文件。使用可信的同一 Git 提交、相同补丁版本的 Go 工具链、Make、Git 和 Python 3.11+。先在干净的源码根目录用 `go mod download` 准备模块缓存。将九个文件放在检出目录之外，`CHECKSUMS` 取自可信构建记录中 `SHA256SUMS` 文件本身的 SHA-256。不要用待检查目录自行生成的值代替独立的摘要。核对来源后，在源码根目录执行：

```sh
python3 -B integrations/release_verify.py /path/to/release \
  --checksums-sha256 "$CHECKSUMS" --host darwin-arm64 --source /path/to/swarm-runtime
```

Linux 原生主机使用 `--host linux-amd64`。该命令比对提交、源码快照、完整文件集合与两份 CycloneDX 清单，在临时源码树离线校验模块并重建两个平台的程序。任一程序与下载件摘要不一致时，检查在运行下载件前停止。遇到 `Rebuilt ... differs` 时核对 `local-check.json` 的工具链、源码提交和构建参数，不要重写清单。

两份程序均匹配后，检查归档中的程序、别名、权限及 Demo 源码，再用原始归档里的本机程序执行 CLI、授权契约、补丁重放、ACP 会话恢复、MCP 和 Multica 检查。下载目录保持不变。最后一行 JSON 包含 `native_host`、`head`、`binary_sha256` 和 `checksums_sha256`。重建另一个平台的程序不代表已经在该平台运行过它。

要复验同一批下载件的合成网关，在同一提交的完整源码根目录执行 `python3 -B integrations/stability_gate.py --series gateway --candidate /path/to/release --checksums-sha256 "$CHECKSUMS" --output /path/to/new-report`，并预先安装 Codex 和 Jcode。它包含上述原生复验，并从临时副本运行宿主平台的程序，无需改动 ZIP 解压后的执行权限。

### GitHub 双平台预演和发布

在 Actions → Swarm Runtime release → Run workflow 选择包含此工作流的候选分支。手动运行固定到触发时的提交，只执行两个只读验证作业；即使选中 tag 也不发布。核对作业摘要中的提交与 `SHA256SUMS` 摘要，下载同一次运行的 `swarm-release-<attempt>` 制品（保留 7 天）。预演不创建 tag 或 GitHub Release，旧的手动 `tag` 输入已移除。

Ubuntu 构建并运行 Linux 包，macOS Apple Silicon 按同一制品 ID 下载并复验 macOS 包。`local-check.json` 保留构建时的 `cross_compiled_only`，第二台机器的证据在 macOS 作业日志中。常规 PR 检查、本机复验或 SSH 节点验收均不能代替这两个原生作业。

只有推送与程序版本一致的 `v*` tag 才进入正式发布流程。工作流重新构建并验证，不提升预演制品。触发提交、检出、报告和 tag 解析出的提交必须一致。两项验证成功后，发布作业重新下载原制品，复核摘要和远端 tag 对象，发布说明列出提交和校验文件摘要。需重试时在原 tag 的工作流运行中重跑失败作业。

## 在独立目录试运行

准备 Git、Python 3.11+。在已核对摘要的输出目录执行下列示例。Linux 改用 `swarm-runtime-linux-amd64.tar.gz`。两份包须来自同一构建。

```sh
trial=$(mktemp -d)
tar -xzf swarm-runtime-darwin-arm64.tar.gz -C "$trial"
tar -xzf swarm-native-demo.tar.gz -C "$trial"
"$trial/swarm-runtime/bin/swarmctl" version
python3 -B "$trial/swarm-native-demo/integrations/quickstart.py" \
  --bin "$trial/swarm-runtime/bin/swarmctl" --output "$trial/result"
python3 -B "$trial/swarm-native-demo/integrations/quickstart.py" --verify "$trial/result"
```

CLI Demo 使用合成任务，不请求模型。应得到 `[1, 2, 1]` 和 `3 checks passed`。`result/evidence.json` 中的 `delivery_hash` 是 `delivery.patch` 的 SHA-256。输出路径已存在时直接拒绝，服务及私有状态在退出时清理。

最后一行可以单独重复运行，只需同批次 Demo 包、Python 和 Git。`--verify` 检查当前合成证据、补丁摘要和检查脚本，在独立临时 Git 索引中重放并逐字节比对两个预期文件，再执行随包的三项检查。它不启动 Runtime，也不会在 `result` 中生成代码。此检查不验证来源签名或真实模型的交付。

### 试用 ACP 或 T3

使用上面解压得到的两个目录即可，无需先运行 CLI 样例。下面两种方式任选其一。第一条用包内的 `swarm acp --demo` 创建会话，重启 Provider 后核对历史和状态。第二条需要 PATH 中有 `t3`，会在临时目录启动实际 T3 服务，重启后查询原线程，不打开浏览器或改写个人配置。

```sh
python3 -B "$trial/swarm-native-demo/integrations/acp_demo.py" --bin "$trial/swarm-runtime/bin/swarm"
```

```sh
python3 -B "$trial/swarm-native-demo/integrations/acp_demo.py" --bin "$trial/swarm-runtime/bin/swarm" --t3
```

预期 `provider` 分别为 `acp` 或 `t3`，`restored`、`source_clean` 均为 `true`。`counts=[1,1,1]` 说明一个 Run、一次固定验证任务和一次集成，100 个区间用例通过后停在 `awaiting_review`。每次启动只使用独立的临时仓库和合成任务。发布复验只执行第一种，不代表第二种或真实模型已验收。

### 试用 Orca 或 Multica

需要另试 Orca 时，执行：

```sh
python3 -B "$trial/swarm-native-demo/integrations/orca/install_demo.py" \
  --root "$trial/pilot" --bin "$trial/swarm-runtime/bin/swarmctl"
```

安装脚本只在新建的 `pilot` 目录准备合成 Git 仓库、私有配置、状态及工具，不改工作台。将其输出的绝对路径作为单独测试 Bot 的 stdio 命令。按 `examples/swarm-demo/ORCA-BOT.md` 选择固定动作试点方式。直接使用命令时需要显式代号；传入 `--native-bot` 使用宿主身份时禁止传 `conversation`。安装目录含运行时生成的令牌及回执，不应作为发布包分发。

`workbench.py` 只查询已绑定的原生 Demo 会话，不会自动选中上述 Demo。使用前显式指定 `SWARMCTL`、`SWARM_HOME`、`SWARM_ADDR` 及测试工作台环境；查看参数可执行 `python3 -B "$trial/swarm-native-demo/integrations/workbench.py" --help`。

Orca 默认按需启停自己的 Demo 服务，不与上述 T3 示例共享实例。`integrations/multica/profile.py` 是受限适配器，需隔离的 Multica 实例提供工作区、任务绑定和本机 `adapter.json`，包内不带任何账号和运行配置。可用 `python3 -B "$trial/swarm-native-demo/integrations/multica/profile.py" models` 确认返回 `swarm/demo`。跨端联验需在对应源码树中另行执行。
