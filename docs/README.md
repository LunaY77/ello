# Ello 重构设计文档

本目录保存 Ello 重构的规范性设计、模块契约和架构决定。每个设计结论只有一个权威位置；本索引只提供阅读路径和按任务查找入口。

## 阅读路径

1. [宏观架构](design/architecture.md)：系统边界、基座与部署 profile、daemon、通信、存储和故障恢复。
2. [Agent 架构](design/agent.md)：Agent API、ReAct Loop、Context、Tool、TaskRegistry 和 Multi-Agent。
3. [工程基础](design/engineering.md)：Server/Client 分包、Python/TypeScript 技术栈、codegen、测试和规范。

## 按任务查找

| 修改类型 | 必读文档 |
| --- | --- |
| 改变 Server、daemon、Client 或部署边界 | [宏观架构](design/architecture.md) |
| 改变装配根、部署 profile、`ELLO_HOME` 目录布局或 SDK 接入 | [装配根与部署 profile](modules/assembly.md)、[宏观架构](design/architecture.md) |
| 改变 Agent Loop、Context、Tool、Task 或 Multi-Agent | [Agent 架构](design/agent.md) |
| 改变 SQLite 表、投影规则、输入队列存储、迁移或跨进程恢复 | [存储设计](modules/storage.md)、[Session](modules/session.md#投影挂接点t2) |
| 往 SQLite 新增表（定时任务等） | [存储设计](modules/storage.md#迁移约定) |
| 改变 SessionStore、会话记录格式、MessageLog、create/resume、会话级控制面 | [Session](modules/session.md) |
| 改变会话列表、fork、rewind、export 或 delete | [会话操作](modules/session-ops.md)、[Session](modules/session.md) |
| 改变会话注册表、输入队列、中断、快照与订阅、会话事件、切换模型与 effort、自动标题、用量、stop/drain | [Engine 与会话服务](modules/engine.md)、[Session](modules/session.md) |
| 改变 compaction 触发、切点、摘要或视图 | [Compaction](modules/compaction.md) |
| 改变请求级工具输出裁剪的水位、截断规则或触发 | [请求级工具输出裁剪](modules/context-pruning.md)、[Compaction](modules/compaction.md) |
| 改变用户输入类型、图片输入或项目指令文件 | [Agent 架构](design/agent.md) §5.1.1、§5.4 |
| 改变 Environment 端口或本机实现 | [Environment](modules/environment.md) |
| 改变 Skill 的发现、覆盖、catalog 或 `skill` 工具 | [Skill](modules/skills.md)、[skill 工具](tools/skill.md) |
| 改变定时任务的触发、补跑、时区、`schedule.*` 方法或 `schedule` 工具 | [定时任务](modules/schedule.md)、[schedule 工具](tools/schedule.md) |
| 改变记忆的文件格式、索引注入、memory 工具、后台抽取或 dream | [Memory](modules/memory.md)、[memory_read](tools/memory_read.md)、[memory_write](tools/memory_write.md)、[memory_delete](tools/memory_delete.md) |
| 改变会话级 source 的装配或 Engine 的会话钩子 | [Session](modules/session.md)、[Engine](modules/engine.md)、[Memory](modules/memory.md) §8 |
| 改变 Channel 的绑定、白名单、`/new`、进度卡片节流、`request_user_input` 的渠道投递，或飞书适配器的配置、事件与卡片 | [Channel](modules/channel.md)、[飞书适配器](modules/channels/feishu.md)、[Engine](modules/engine.md) |
| 改变内置工具的参数、输出或行为 | [内置工具](tools/README.md) 与对应工具文档 |
| 改变 `request_user_input` 的问题与回答模型、挂起与应答、`session.respond`、取消与重启后的形态 | [request_user_input](tools/request_user_input.md)、[Engine 的待应答请求](modules/engine.md#待应答请求)、[协议的待应答请求](protocol/README.md#待应答请求) |
| 改变工具模式、`run_code`、嵌套调用或 Code Mode worker | [Code Mode](modules/code-mode.md)、[Agent 架构](design/agent.md) §6.3 |
| 改变 `config.toml` 结构、项目层配置或优先级 | [配置](modules/config.md) |
| 改变 `ello-server exec` | [Headless 执行](modules/exec.md) |
| 改变 daemon 的启动、锁、停止、`ello daemon` 命令或 Launcher | [daemon 与 Launcher](modules/daemon.md)、[宏观架构](design/architecture.md) §3.4、§7 |
| 改变 WebSocket 监听、帧上限、背压与写超时、关闭码、`ello-server serve` 或 Python 测试客户端 | [传输层](modules/transport.md)、[协议 v1](protocol/README.md#公共契约)、[daemon 与 Launcher](modules/daemon.md#本机-serve-的启动与收尾) |
| 改变模型错误、429/5xx 重试或 provider 请求 | [模型请求重试](modules/model-retry.md)、[Agent 架构](design/agent.md) |
| 改变异常分类、错误映射或取消 | [异常与错误处理](modules/error-handling.md)、[错误码规范](modules/error-codes.md) |
| 改变日志、Trace 或 Langfuse | [可观测性](modules/observability.md)、[异常与错误处理](modules/error-handling.md) |
| 改变 Trajectory 的格式、采集时机或外部回填规则 | [Trajectory](modules/trajectory.md)、[Session](modules/session.md) |
| 改变 Python/Client 包布局、schema 生成或测试命令 | [工程基础](design/engineering.md) |
| 改变 App 的界面、token、组件、命令面板、快捷键或可访问性 | [App 设计规范](design/app-ui.md) |
| 改变 App 的技术栈、shadcn 组件、状态管理、Tauri 桥接、连接管理或构建 | [App 工程](modules/app.md)、[App 设计规范](design/app-ui.md) |
| 改变 TUI 与 App 共用的 `/` 命令（会话命令注册表）、共享命令或排序规则 | [TS Client §命令注册表](modules/client.md#命令注册表)、[TUI](modules/tui.md#11-扩展点)、[App 设计规范 §4.5](design/app-ui.md#45-会话命令) |
| 改变 App 命令面板（全局启动器）的条目或注册方式 | [App 工程 §命令面板启动器](modules/app.md#命令面板启动器)、[App 设计规范 §5](design/app-ui.md#5-命令面板) |
| 改变协议请求、响应、通知、握手、错误映射或 schema 生成 | [协议 v1](protocol/README.md)、[宏观架构](design/architecture.md) |
| 改变 `ello -p` 的 stream-json 输出、退出码或 SIGINT 行为 | [stream-json](protocol/stream-json.md)、[协议 v1](protocol/README.md) |
| 改变 TS Client 的连接与重连、会话状态 reducer、工具视图模型或 TUI 与 App 共用的斜杠命令 | [TS Client](modules/client.md)、[协议 v1](protocol/README.md) |
| 改变 TUI 屏幕模型、工具卡片、Markdown、composer、快捷键或主题 | [TUI](modules/tui.md)、[协议的工具渲染](protocol/README.md#工具渲染) |
| 改变斜杠命令、`@file`/`$skill` 补全、`!` 命令、resume picker、用量 footer 或 `request_user_input` 面板 | [TUI §11–§15、§18](modules/tui.md#12-斜杠命令)、[会话操作](modules/session-ops.md) |
| 编写测试或新增测试分层 | [工程基础](design/engineering.md) |

## 文档分区

- [design/](design/README.md)：宏观和工程设计。
- [modules/](modules/README.md)：模块专题设计。
- [protocol/](protocol/README.md)：跨语言协议和 schema 生成约束。
- [tools/](tools/README.md)：每个内置工具的权威设计。

## 维护规则

设计文档记录当前目标、职责、理由和不变量，不记录聊天过程或被放弃的路径。模块新增时先在对应分区建立模块说明，再从总览文档链接；不要在根目录增加第二份总体设计。
