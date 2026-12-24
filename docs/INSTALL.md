# Swarm Runtime · 平台包安装 / Install a platform build

适用 macOS Apple Silicon 或 Linux x86-64。先核对所用平台归档的来源及 SHA-256，再解压到新目录。在解压出的 `swarm-runtime` 目录执行以下命令。仅查看版本可直接运行 `./bin/swarmctl version`。

Use the macOS Apple Silicon or Linux x86-64 archive for your host. Verify the archive against a trusted SHA-256 before extracting into a fresh directory. Run these commands from the extracted `swarm-runtime` directory. For a portable version check, run `./bin/swarmctl version` directly.

## 安装 / Install

```sh
swarm_bin="$HOME/.local/opt/swarm/current-build/bin"
python3 -I -B install.py install --bin "$swarm_bin"
"$swarm_bin/swarmctl" version
export PATH="$swarm_bin:$PATH"
```

安装器需要 Python 3.11+，不需要 Go 或 Make。`package.json` 用来核对平台和程序摘要，不能替代来源核验。安装器创建 `swarmctl`、三个相对链接 `swarm`、`swarmd`、`swarm-mcp` 及 `.swarm-install.json`。任何同名文件已存在时请选择新目录。不会创建实例、修改 shell 启动文件或启动服务。使用项目仍需 Git；模型任务另需配置 Codex、Jcode 和 Magpie。

Installation requires Python 3.11+, without Go or Make. The bundled `package.json` checks platform and binary consistency, not publisher identity. The installer creates the four commands and a receipt. Use a fresh directory if any name is occupied. Installation does not start services, create state or edit your shell profile. Git is required for projects. Model tasks also require configured Codex, Jcode and Magpie.

## 模型任务前检查 / Before model tasks

安装后从任意目录执行 `swarmctl gateway-check`。也可以在解压目录直接运行下面的脚本。只需要 Python 3.11+ 和 PATH 中的 Magpie。使用临时配置和本地模拟上游，无需下载源码或登录模型账号。不会启动负载测试或创建 Run。

After installation run `swarmctl gateway-check` from any directory, or run the script below from the extracted directory. Use Python 3.11+ with Magpie on PATH. This uses temporary settings and synthetic loopback providers. No checkout, model account, load test or Run is involved.

```sh
python3 -I -B gateway_check.py
```

`passed=true` 且退出码为 0，表示两组共 24 个分类样本通过，不代表真实模型或额度可用。失败时先停止派工，查看 `failures`。`probe_unavailable` 表示检查无法完成，先核对 `magpie --version`；`classification_unverified` 表示缺少分类回执；`generation_after_classifier_failure` 表示分类异常后网关仍调用了生成端。

Exit 0 with `passed=true` means all 24 samples passed across both groups. It does not verify live models or quota. On failure, hold model tasks and read `failures`: `probe_unavailable` means the check could not finish (check `magpie --version` first), `classification_unverified` means missing classifier receipts, and `generation_after_classifier_failure` means generation continued after classifier failure.

运行 `swarmctl gateway-check --configured` 会阻止该实例发起新的模型请求，包括已有会话的下一次请求。检查失败、中断或服务重启后拦截仍然有效。请修复网关，再用同一实例重跑此命令。只有完整回放通过且服务身份保持一致才能解除拦截。只想观察时，使用不带参数的 `swarmctl gateway-check`。

Running `swarmctl gateway-check --configured` blocks new model requests for this instance, including the next request in an existing session. The block survives failure, interruption and restart. Fix the gateway and rerun the command on the same instance. Only a complete successful replay with unchanged service identity clears the block. For a diagnostic without state changes, use `swarmctl gateway-check` without flags.

## 卸载和同版重装 / Remove and reinstall the same build

先停止使用这些命令的服务。保留原包，明确指定原安装目录。程序、链接或记录改变时请先核对现场；不要并发修改该目录。

Stop services that use these commands first. Keep the original package. Specify the same destination explicitly. If the binary, aliases or receipt changed, inspect them before proceeding. Avoid concurrent changes to that directory.

```sh
python3 -I -B install.py uninstall --bin "$HOME/.local/opt/swarm/current-build/bin"
```

仅移除匹配记录的命令和记录本身，保留其他文件、实例及交付工作树。重装时重复安装命令。只支持全新实例和同版恢复。再分发时请保留 `LICENSE` 和 `THIRD_PARTY_NOTICES.txt`。

Removal preserves other files, instance data and delivery worktrees. Repeat the install command for a same-build reinstall. Only fresh instances and same-version recovery are supported. Keep `LICENSE` and `THIRD_PARTY_NOTICES.txt` with redistributions.
