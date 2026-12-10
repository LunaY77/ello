# Ello 文档总览与导航

> **Agent 速查卡**
> - **唯一权威原则**：每个架构结论、接口契约或模块设计只保留一份权威文档，修改代码时同步更新。
> - **阅读起点**：新人与 Agent 先看 [上手与排障指南](guides/getting-started-and-troubleshooting.md)、[系统总览](architecture/overview.md) 和 [工程基础](architecture/engineering.md)，再按任务直达对应专题。
> - **API 权威契约**：[openapi.json](openapi.json)（路径与操作清单以该自动导出文件为准，由 `make openapi` 生成）。
> - **UI 设计权威**：[DESIGN.md](../DESIGN.md)（默认深色、亮/暗双主题语义 Token、组件交互定稿与视觉门禁）。
> - **研发流程**：[研发与测试 SOP](sop/development-and-qa.md) 与 [前端测试与调试手册](sop/frontend-testing-and-debugging.md)。

本目录收录 Ello 全仓被 Git 追踪的架构设计、模块契约、上手指南、工具说明与研发规范。

## 推荐阅读顺序

1. [上手与排障指南](guides/getting-started-and-troubleshooting.md)：环境准备、一键启动、常用开发模式与高频问题排查。
2. [系统总览与宏观架构](architecture/overview.md)：三层形态、36 表控制库与 JSONL v4 会话正文分工、核心领域关系与故障恢复。
3. [工程基础](architecture/engineering.md)：仓库目录、技术栈、包依赖边界、测试分层与全仓唯一完整命令表。
4. [全栈功能串联实战](guides/fullstack-feature-walkthrough.md)：以端到端需求为例，串通后端 Schema/路由/OpenAPI 到前端生成类型与测试。
5. [研发与测试 SOP](sop/development-and-qa.md) 与 [DESIGN.md](../DESIGN.md)：立项到合入流程、五层验证体系与桌面端视觉交互规范。

## 全仓文档地图

### 1. 上手与实战指南（`docs/guides/`）
- [上手与排障指南](guides/getting-started-and-troubleshooting.md)：从零启动 Ello 服务端、Web 端与桌面端壳，以及端口/Token/模型常见报错排查。
- [全栈功能串联实战](guides/fullstack-feature-walkthrough.md)：一条全栈需求如何穿过数据库、Service、OpenAPI、前端 Query/SSE 与 E2E 测试。

### 2. 系统架构与工程（`docs/architecture/`）
- [系统总览与宏观架构](architecture/overview.md)：三层系统全景图、核心领域 ER 图、组合根、双存储职责与关键架构决策。
- [工程基础](architecture/engineering.md)：仓库布局、技术栈版本、包边界、测试组织与完整 `Makefile` / 脚本命令表。

### 3. Agent 内核（`docs/kernel/`）
- [Agent 循环与模型层](kernel/agent-loop.md)：纯 Python 内核 `ello_agent`、无状态 OpenAI Responses API、ReAct 循环、重试策略与错误边界。
- [15 个内置工具参考](kernel/builtin-tools.md)：全部内置 coding、记忆、任务与检索工具的参数、输出与调度约束。
- [会话、上下文与记忆](kernel/session-context-and-memory.md)：JSONL v4（`<session_id>.v4.jsonl`）会话持久化、上下文裁剪与压缩、记忆存储与索引注入。
- [运行时、环境与扩展](kernel/runtime-and-extensions.md)：`Environment` 端口与本机实现、Skill 发现与加载、任务注册与 SDK 装配边界。

### 4. Ello 服务端与控制面（`docs/backend/`）
- [控制面与服务架构](backend/control-plane.md)：常驻进程 `ello serve`、FastAPI 路由、Run 调度与生命周期管理。
- [多 Bot、群聊、Swarm 与工作流](backend/bots-swarm-and-workflows.md)：Bot 注册表、多 Bot 群聊（`bot_groups`）、工作项（`work_items`）、Swarm 派发与定时/事件工作流。
- [工作区、Git 与 PTY 终端](backend/workspace-and-pty.md)：项目/Worktree 管理、代码浏览与评审评论、文件检索及真实 PTY 终端会话。
- [多引擎执行协议（Harness）](backend/harness-protocols.md)：Native / Claude / Codex / Agy 四种引擎的进程管理、输出解析与线程增量同步。
- [控制面数据库 Schema 与迁移](backend/database-schema-and-migrations.md)：36 张 SQLite ORM 表分组说明、索引约束、乐观锁与 Alembic 迁移规范。
- [实时流式同步协议](backend/realtime-streaming-protocols.md)：Global Delta SSE（`/v1/events/stream` + 兜底 `/v1/events/changes`）、单会话 SSE 与 WS 协议细节。
- [受管浏览器与宿主桥接](backend/browser-and-host-bridge.md)：内置浏览器标签账本、人工接管状态机（`control_epoch`）与桌面宿主桥接协议。
- [本机 Internal Agent Bridge](backend/internal-agent-bridge.md)：默认 `127.0.0.1` 临时端口与可选 UDS 桥接、单 Run 临时凭据与宿主原语 CLI。
- [权限门禁与统一收件箱](backend/permissions-and-inbox.md)：四级权限策略、Shell AST 安全放行规则、人工审批与 `inbox_items` 决策流转。
- [外部渠道连接器](backend/connectors.md)：连接器抽象、路由与白名单 ACL、外发队列（Outbox）幂等投递与飞书接入。

### 5. 前端与桌面端（`docs/frontend/` & `DESIGN.md`）
- [前端与桌面端架构](frontend/client-architecture.md)：`@ello/app` 模块分层、单向依赖、状态边界与基础工程结构。
- [桌面端壳（Desktop）实现指南](frontend/desktop-electron.md)：Electron 40 主进程、受控 Token/HTTP/SSE/CDP 代理、原生 `WebContentsView` 与遮挡避让。
- [前端数据流与实时同步](frontend/data-flow-and-realtime-sync.md)：`ConnectionSession`、TanStack Query 缓存失效、Global Delta SSE 与单会话流式草稿对账。
- [核心交互功能实现指南](frontend/core-features-guide.md)：Bot 优先侧栏、群聊、多模态输入器、Mission Control 与右侧工作台的代码导读。
- [桌面端设计规范](../DESIGN.md)：视觉哲学、亮/暗双主题语义 Token、全部核心界面交互定稿、快捷键总表与自动化验收门禁。

### 6. 运维、配置、契约与测试（`docs/operations/`、`docs/sop/`、`docs/openapi.json`）
- [配置、错误码、可观测性与部署](operations/config-errors-and-observability.md)：`$ELLO_HOME/config.toml` 校验、五位错误码、Loguru 日志、Langfuse v4 OTLP 追踪、Docker/launchd/systemd 部署与 Magpie 集成。
- [研发与测试 SOP](sop/development-and-qa.md)：从立项到合入的 5 阶段流程、CI 分流、前端质量红线与五层验证体系。
- [前端测试与调试手册](sop/frontend-testing-and-debugging.md)：Vitest、Storybook 双主题巡检、Playwright 离线冒烟与真后端全栈冒烟排错指南。
- [控制面 OpenAPI 3.1 契约](openapi.json)：由 `make openapi` 从后端源码自动导出的唯一 HTTP 接口契约。

## 按改动类型速查

| 你要修改的内容 | 先读这些文档 |
| --- | --- |
| 首次搭建环境、本地启动或排查报错 | [上手与排障指南](guides/getting-started-and-troubleshooting.md) |
| 完整落地一个前后端联动新功能 | [全栈功能串联实战](guides/fullstack-feature-walkthrough.md) |
| 整体边界、双存储职责、崩溃恢复或核心表关系 | [系统总览与宏观架构](architecture/overview.md) |
| 仓库目录、依赖升级、构建或校验命令 | [工程基础](architecture/engineering.md) |
| ReAct 循环、模型请求、重试或图片输入 | [Agent 循环与模型层](kernel/agent-loop.md) |
| 会话 JSONL v4、上下文裁剪/压缩或记忆抽取 | [会话、上下文与记忆](kernel/session-context-and-memory.md) |
| 本地执行环境、Skill 机制或 SDK 嵌入 | [运行时、环境与扩展](kernel/runtime-and-extensions.md) |
| 15 个内置工具的参数、调度或行为 | [15 个内置工具参考](kernel/builtin-tools.md) |
| `ello serve` 控制面、数据库迁移或实时 SSE 协议 | [控制面与服务架构](backend/control-plane.md)、[数据库 Schema 与迁移](backend/database-schema-and-migrations.md)、[实时流式同步协议](backend/realtime-streaming-protocols.md) |
| 多 Bot、群聊、工作项、Swarm 协作或工作流 | [多 Bot、群聊、Swarm 与工作流](backend/bots-swarm-and-workflows.md) |
| 外部 Harness（Claude/Codex/Agy）、Internal Bridge 或 PTY/工作区 | [多引擎执行协议](backend/harness-protocols.md)、[本机 Internal Agent Bridge](backend/internal-agent-bridge.md)、[工作区、Git 与 PTY 终端](backend/workspace-and-pty.md) |
| 受管浏览器或宿主桥接 | [受管浏览器与宿主桥接](backend/browser-and-host-bridge.md) |
| 权限策略、Shell AST 放行或审批收件箱 | [权限门禁与统一收件箱](backend/permissions-and-inbox.md) |
| 外部渠道（飞书等）收发与外发队列 | [外部渠道连接器](backend/connectors.md) |
| 前端架构、桌面端壳、SSE 同步或核心页面实现 | [前端与桌面端架构](frontend/client-architecture.md)、[桌面端壳实现指南](frontend/desktop-electron.md)、[前端数据流与实时同步](frontend/data-flow-and-realtime-sync.md)、[核心交互功能实现指南](frontend/core-features-guide.md) |
| 视觉 Token、布局对齐、组件交互或快捷键 | [DESIGN.md](../DESIGN.md) |
| `config.toml`、错误码、日志、Langfuse 追踪或部署模板 | [配置、错误码与可观测性](operations/config-errors-and-observability.md) |
| 分支管理、PR 规范、测试门禁与前端调试 | [研发与测试 SOP](sop/development-and-qa.md)、[前端测试与调试手册](sop/frontend-testing-and-debugging.md) |

## 维护约定

- 文档只记录当前生效的设计目标、职责边界与不变量，不记录讨论过程或已废弃的历史方案。
- 本地调研与临时草稿统一放在被 `.gitignore` 忽略的 `docs/research/`、`docs/.scratch/` 或 `design/mockups/` 中，绝不提交入库。
