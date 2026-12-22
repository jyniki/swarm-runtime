# Swarm Studio UI/UX 研究与 V2 选型

更新：2026-12-18（上海）｜研究对象：Studio 独立工作台，不改变 Runtime 契约。

本页整理侧会话调研。已核对 Zilin 中文索引、Devin Composer 和 Thread Chat 示例，其他条目为候选资料。技术栈待实测，原型为单文件 HTML，未安装下列组件。

## 结论先行

初版原型的问题是：深绿固定侧栏过重，首屏任务图占据过多空间，右侧参数面板过早展开，卡片数量多，但用户最常用的输入区不够突出。V2 将主界面改为**对话优先，任务图和 Worker 按需展开，检查器按需出现**。

用户可以只使用 Studio 完成一次 Run：选项目和基线、输入需求、看总控计划、观察 Worker、看变更、验收和拿交付位置。Orca、T3、Multica 是并列适配器，跨端接续是附加能力。

## 参考拆解

|参考|提取的交互|保留到 Studio 的形式|
|---|---|---|
|Zilin Playground / Devin Composer|上下文条、输入区、工具栏、变更栏|常驻 SwarmComposer；项目、基线、权限、附件集中在输入区上沿；命令和上下文可收起。|
|Zilin Thread Chat|主线程、分支和自适应列|同一 Run 的 WorkerGroup 作为可折叠内联分支；不创建第二套任务状态。|
|Phasor|DAG、并排协作、任务看板、画布|默认对话，按需切换 WorkerGrid、Graph、Board；拖动只改变视图，不派工。|
|Claude 风格对话|长文本、工具调用、恢复输入|消息区保持窄阅读宽度；工具调用折叠；底部输入区始终可见。|
|Linear / macOS|中性背景、紧凑导航、低干扰工具栏|浅色中性侧栏、232–264px；正文 15–16px；靛紫只做强调；不使用持续光效。|

参考链接：

- <https://playground.zilin.im/>
- <https://github.com/hifizz/playground.zilin.im/blob/main/app/devin-composer/demo.tsx>
- <https://github.com/hifizz/playground.zilin.im/blob/main/app/thread-chat/thread-chat-demo.tsx>
- <https://ui.shadcn.com/docs/ai-elements>
- <https://www.assistant-ui.com/docs/runtimes/custom/external-store>
- <https://diffs.com/docs>
- <https://reactflow.dev/learn/advanced-use/performance>
- <https://linear.app/now/how-we-redesigned-the-linear-ui>
- <https://code.visualstudio.com/docs/agents/run/agents-window>
- <https://github.com/emo-xiaoyu/Phasor>

## 三套视觉方向

原型文件：[studio-v2.html](archive/studio-v2.html)。切换不会丢失同一个区间库任务、草稿和执行状态。

|方案|视觉与交互|优点|风险|判断|
|---|---|---|---|---|
|A · Linear/macOS|浅中性、细边框、紧凑侧栏、中央窄对话、检查器浮出|日常使用安静，项目和输入突出，适合长时间工作|高密度并行不够显眼|作为默认基线|
|B · Claude/Devin|对话中心、常驻 Composer、工具调用折叠、变更摘要内联|需求输入、追加约束和恢复最顺手|任务图需要主动打开|作为默认运行空间|
|C · Phasor/专业编排|深浅可切、WorkerGrid、阶段 DAG、看板和 Inspector|并行调度、审查和多任务观察最强|首屏信息密度高，容易变成监控台|作为按需工作区|

建议采用 **A 的视觉、B 的默认工作流、C 的按需视图**，不要三套并存成主题配置。用户可切换“运行空间 / 并行 / 验收”，不能切换三套产品逻辑。

## 组件策略

|层|首选|使用边界|
|---|---|---|
|基础组件|React + TypeScript + Tailwind + shadcn/ui|先确定语义和键盘操作，再换样式。Base UI 与 Radix 只选一个。|
|AI 交互|AI Elements 的 Prompt Input、Message、Confirmation、Tool、Reasoning、Task|只做呈现和输入，不让组件拥有 Run 状态；Runtime 是唯一状态源。|
|运行时状态|TanStack Query + Zustand|Query 缓存服务端快照，Zustand 保存窗口、筛选和草稿。不要维护第二套 Run reducer。|
|消息与分支|自建 MessageList + WorkerGroup|只有一个 External Store；分支是事件视图，不是新调度器。assistant-ui 仅在外部 Runtime 适配成本可控时评估。|
|差异|`@pierre/diffs` 优先|先支持文本、重命名、二进制摘要和过期提示；不在第一版嵌入完整 IDE。|
|任务图|React Flow 按需加载|只在 Graph 视图加载；控制节点数量和布局，不在每条消息渲染。|
|输入|Tiptap 或轻量 contenteditable|支持 `@` 上下文、`/` 命令、附件提示、权限和基线信息；先做普通文本。|
|动效|Motion 或 CSS transition|120–240ms，支持 `prefers-reduced-motion`；状态改变用颜色和文字，不靠闪烁。|
|图标|Lucide|线性、低对比、可访问名称。|
|后置|Monaco、xterm.js、Canvas 大地图|只有真实交付和 Worker 输出验证后再引入，避免首版包体和性能负担。|

## V2 页面结构

```text
┌──────────────────────────────────────────────────────────────┐
│ workspace / project     Run-128     [运行空间] [⌘K] [连接状态] │
├──────────────┬───────────────────────────────┬───────────────┤
│ 项目与历史     │ 主控会话                        │ 检查器（按需）  │
│                │                               │               │
│ 搜索           │ 用户需求                        │ Run 摘要        │
│ interval-lab   │ Codex 计划                      │ 当前节点        │
│ 待验收 1       │ WorkerGroup（折叠）              │ 写范围          │
│ 最近 Run       │ 变更摘要                         │ 模型观测        │
│                │ 事件 / 恢复 / 审批                │ 交付位置        │
│                │                               │               │
│                ├───────────────────────────────┤               │
│                │ SwarmComposer                  │               │
└────────────────┴───────────────────────────────┴───────────────┘
```

常驻信息只有：当前项目、Run 状态、主控回复、任务进度、输入区和连接状态。模型、推理档位、成本、节点、原始工具调用只在检查器或 WorkerGroup 展开后出现；缺失值显示“未知”。

## 原型验证范围

浏览器中对同一个 RUN-128 比较三种布局和浅深主题。已操作并排、聚焦、任务图、行级反馈、要求修改和验收，切换主题与视图保留演示草稿。示例仅含两个 Worker，附件为内置样例，消息不发送。没有真实授权、真实工具流、版本化反馈或代码合并；刷新会重置。以下为正式客户端验收标准。

## 验收清单

1. 同一个任务在 A/B/C 视图切换不创建 Run，不增加尝试，不改变游标。
2. 关闭窗口、断开连接和重新打开只影响展示；只有明确取消才改变 Runtime 状态。
3. 输入区能显示项目、基线、权限和附件范围；无授权时按钮禁用并说明原因。
4. 当前契约内的事件乱序、断线、重复和迟到快照不会让终态回退。契约不匹配只给诊断，不显示业务内容。
5. WorkerGrid 和 Graph 延迟加载；普通对话不引入 Canvas 或大图性能开销。
6. Studio 没有 Runtime 时明确显示“离线演示”，不伪造模型日志、测试结果或交付位置。
