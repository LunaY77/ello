# 总体设计

本目录定义 Ello 的系统级设计：三层形态与模块边界、Agent 内核架构、工程组织以及桌面端界面规范。

- [宏观架构](architecture.md)：三层形态、存储与事实归属、故障恢复机制与核心扩展点。
- [Agent 架构](agent.md)：纯 Python 内核 `ello_agent` 的接口、无状态模型层、ReAct Loop、Context、Tool 与 `ToolGate`。
- [工程基础](engineering.md)：仓库目录布局、Python 与前端技术栈、包依赖边界、测试分层与构建命令。
- [App 设计规范](app-ui.md)：桌面端视觉 token、布局、组件、交互规则、快捷键与可访问性。
