# Ello 设计文档

本目录保存 Ello 的规范性设计、模块契约与工具参考。每个设计结论只有一个权威位置；本索引提供阅读路径和按任务查找入口。

## 阅读路径

1. [研发与测试 SOP](sop/development-and-qa-sop.md)：目录规范、GitHub Issue/PR/CI 流程、OpenDesign 设计门禁与五层 AI 视觉自测标准。
2. [宏观架构](design/architecture.md)：三层形态、存储与事实归属、故障恢复与扩展边界。
3. [Agent 架构](design/agent.md)：纯 Python 内核 `ello_agent`、无状态 Responses API、ReAct Loop、Context、Tool 与 `ToolGate`。
4. [服务与控制面](modules/shell.md)：常驻进程 `ello serve`、SQLite 控制面、事件驱动 Worker、外发队列与 HTTP/SSE 协议。
5. [工程基础](design/engineering.md)：仓库目录、Python 与前端技术栈、包依赖边界、测试分层与构建命令。
6. [App 设计规范](design/app-ui.md)、[设计中心](../design/README.md) 与 [App 工程](modules/app.md)：桌面端视觉交互规范、API 长轮询与流式消费、状态管理及 Tauri 桥接。

## 按任务查找

| 修改类型 | 必读文档 |
| --- | --- |
| 改变内核与服务的边界、存储分工或故障恢复 | [宏观架构](design/architecture.md) |
| 改变常驻守护进程、SQLite 控制面、HTTP API、长轮询或 SSE 流式输出 | [服务与控制面](modules/shell.md) |
| 改变装配根、`$ELLO_HOME` 目录布局、端口组装或 SDK 嵌入 | [装配根](modules/assembly.md)、[宏观架构](design/architecture.md) |
| 改变 Agent Loop、无状态模型层、Context、Tool、`ToolGate` 或 `TaskRegistry` | [Agent 架构](design/agent.md) |
| 改变分派机制、子会话、执行边界、外部 Harness（Claude Code）或 `delegate` 工具 | [分派与 Harness](modules/delegation.md)、[delegate 工具](tools/delegate.md) |
| 改变原生工具权限规则、人工审批流或审批回放 | [权限门禁与审批流](modules/permissions.md) |
| 改变 SessionStore、会话记录格式、MessageLog、create/resume、会话级控制与内核会话列表 | [Session 与会话持久化](modules/session.md) |
| 改变会话列表的过滤或删除 | [会话操作](modules/session-ops.md)、[Session 与会话持久化](modules/session.md#会话列表) |
| 改变 compaction 触发、切点、摘要或视图 | [Compaction](modules/compaction.md) |
| 改变请求级工具输出裁剪的水位、截断规则或触发 | [请求级工具输出裁剪](modules/context-pruning.md)、[Compaction](modules/compaction.md) |
| 改变用户输入类型或图片校验 | [Agent 架构](design/agent.md#63-用户输入与图片校验) |
| 改变 Environment 端口或本机实现 | [Environment](modules/environment.md) |
| 改变 Skill 的发现、覆盖、catalog 或 `skill` 工具 | [Skill](modules/skills.md)、[skill 工具](tools/skill.md) |
| 改变定时器、免打扰时段、主动沉默与 `timer` / `send_message` 工具 | [主动性与定时器](modules/schedule.md)、[timer 工具](tools/timer.md)、[send_message 工具](tools/send_message.md) |
| 改变记忆的文件格式、索引注入、后台抽取、`dream`、HTTP API 或记忆工具 | [Memory](modules/memory.md)、[memory_read](tools/memory_read.md)、[memory_write](tools/memory_write.md)、[memory_delete](tools/memory_delete.md) |
| 改变 Connector 端口、外发队列拆片与幂等投递，或飞书长连接子进程与卡片降级 | [Connector](modules/connector.md)、[飞书连接器](modules/connectors/feishu.md) |
| 改变内置工具或主助手工具的参数、输出、调度与 `FileReadState` | [工具参考](tools/README.md) 与对应工具文档 |
| 改变 `$ELLO_HOME/config.toml` 结构、模型配置或字段校验 | [配置](modules/config.md) |
| 改变模型错误、429/5xx 重试或 provider 请求 | [模型请求重试](modules/model-retry.md)、[Agent 架构](design/agent.md#4-模型层无状态-responses-api) |
| 改变异常分类、错误映射或取消 | [异常与错误处理](modules/error-handling.md)、[错误码规范](modules/error-codes.md) |
| 改变日志、Trace 或 Langfuse | [可观测性](modules/observability.md)、[异常与错误处理](modules/error-handling.md) |
| 改变 Docker、systemd、launchd 部署或 Magpie 模型热切换插件 | [部署与 Magpie 模型集成](modules/deployment.md) |
| 改变仓库目录、Python/前端包布局、测试分层或校验构建命令 | [工程基础](design/engineering.md) |
| 改变 App 的界面 token、布局、组件、交互、快捷键或可访问性 | [App 设计规范](design/app-ui.md) |
| 改变 App 的技术栈、API 长轮询/SSE、状态管理、Tauri 桥接、连接与构建 | [App 工程](modules/app.md)、[App 设计规范](design/app-ui.md) |

## 文档分区

- [design/](design/README.md)：宏观架构、Agent 内核、工程基础与 App 设计规范。
- [modules/](modules/README.md)：常驻服务、内核公共能力与客户端/部署的模块专题设计。
- [tools/](tools/README.md)：全部内置工具与主助手工具的权威参考。

## 维护规则

设计文档记录当前目标、职责、理由和不变量，不记录聊天过程或被放弃的路径。模块新增时先在对应分区建立模块说明，再从总览文档链接；不要在根目录增加第二份总体设计。
