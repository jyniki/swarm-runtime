# Swarm Runtime 图源

README 展示的架构图和执行流程图使用 Mermaid 源文件生成，导出时固定白色背景，避免 GitHub 深色主题改变图的可读性。

源文件：

- [`swarm-architecture.mmd`](swarm-architecture.mmd)
- [`swarm-execution-flow.mmd`](swarm-execution-flow.mmd)

重新生成 SVG 和 PNG：

```sh
mkdir -p docs/diagrams/rendered
mmdc -i docs/diagrams/swarm-architecture.mmd \
  -o docs/diagrams/rendered/swarm-architecture.svg \
  -b white -t neutral -w 1600 -H 980
mmdc -i docs/diagrams/swarm-execution-flow.mmd \
  -o docs/diagrams/rendered/swarm-execution-flow.svg \
  -b white -t neutral -w 1500 -H 1200
```

图中关系依据当前 `swarm/3` Runtime 实现和 [发布记录](../release-3.md)。如果组件边界、模型路由或恢复语义改变，需要同时更新 `.mmd` 源图、导出图和 README 说明。
