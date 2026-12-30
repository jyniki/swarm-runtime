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

安装器需要 Python 3.11+，不需要 Go 或 Make。`package.json` 用来核对平台和程序摘要，不能替代来源核验。安装器创建 `swarmctl`、三个相对链接 `swarm`、`swarmd`、`swarm-mcp` 及 `.swarm-install.json`。任何同名文件已存在时请选择新目录。不会创建实例、修改 shell 启动文件或启动服务。使用项目仍需 Git；模型任务另需配置 Codex、Jcode 和两个原生端点。

Installation requires Python 3.11+, without Go or Make. The bundled `package.json` checks platform and binary consistency, not publisher identity. The installer creates the four commands and a receipt. Use a fresh directory if any name is occupied. Installation does not start services, create state or edit your shell profile. Git is required for projects. Model tasks also require configured Codex, Jcode and two native endpoints.

## 模型任务前检查 / Before model tasks

原生路由直接连接两个服务。`swarmctl init` 后，将下面的 `providers` 合并到 `$SWARM_HOME/config.json`，保留初始化生成的其他字段。同时替换示例地址、两个模型名和可选的 `controller_key`、`worker_key`；判档由 Runtime 本地完成。也可以省略这两个字段，改由运行 `swarmctl` 的进程环境提供 `SWARM_CONTROLLER_KEY`、`SWARM_WORKER_KEY`。Provider JSON 放在项目外，不能提交到 Git。

After `swarmctl init`, merge `providers` into `$SWARM_HOME/config.json` and retain all other generated fields. Replace both addresses, model IDs and optional `controller_key` and `worker_key`. Runtime assesses each task locally. You may omit those fields and supply `SWARM_CONTROLLER_KEY` and `SWARM_WORKER_KEY` in the Runtime process instead. Keep the Provider JSON outside the project and out of Git.

```json
{
  "providers": {
    "controller": "https://controller.example/v1",
    "worker": "https://worker.example/v1",
    "controller_model": "your-provider/your-controller-model",
    "controller_protocol": "responses",
    "worker_protocol": "chat/completions",
    "worker_model": "your-provider/your-worker-model"
  }
}
```

```sh
swarmctl doctor
swarmctl route-check
```

两项检查均不调用模型。`route_available=true` 只说明配置完整。请在准备好项目验证命令后再提交目标。

Neither check calls a model. `route_available=true` confirms configuration only. Register project checks before submitting a goal.
## 卸载和同版重装 / Remove and reinstall the same build

先停止使用这些命令的服务。保留原包，明确指定原安装目录。程序、链接或记录改变时请先核对现场；不要并发修改该目录。

Stop services that use these commands first. Keep the original package. Specify the same destination explicitly. If the binary, aliases or receipt changed, inspect them before proceeding. Avoid concurrent changes to that directory.

```sh
python3 -I -B install.py uninstall --bin "$HOME/.local/opt/swarm/current-build/bin"
```

仅移除匹配记录的命令和记录本身，保留其他文件、实例及交付工作树。重装时重复安装命令。只支持全新实例和同版恢复。再分发时请保留 `LICENSE` 和 `THIRD_PARTY_NOTICES.txt`。

Removal preserves other files, instance data and delivery worktrees. Repeat the install command for a same-build reinstall. Only fresh instances and same-version recovery are supported. Keep `LICENSE` and `THIRD_PARTY_NOTICES.txt` with redistributions.
