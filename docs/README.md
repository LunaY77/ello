# Ello 文档总览与导航

> **Agent 速查卡**
> - **唯一权威原则**：每个架构结论、接口契约或模块设计只保留一份权威文档，修改代码时同步更新。
> - **阅读起点**：新人与 Agent 先看 [上手与排障指南](guides/getting-started-and-troubleshooting.md)、[系统总览](architecture/overview.md) 和 [工程基础](architecture/engineering.md)，再按任务直达对应专题。
> - **API 权威契约**：[openapi.json](openapi.json)（154 条路径 / 201 个操作 / 0 `/internal/` 路径，由 `idl/public/*.proto` 经 `make openapi` 自动生成）。
> - **UI 设计权威**：[DESIGN.md](../DESIGN.md)（默认深色、亮/暗双主题语义 Token、组件交互定稿与视觉门禁）。
> - **研发流程**：[研发与测试 SOP](sop/development-and-qa.md) 与 [前端测试与调试手册](sop/frontend-testing-and-debugging.md)。

本目录收录 Ello 全仓被 Git 追踪的架构设计、模块契约、上手指南、工具参考与研发规范。

## 推荐阅读顺序

1. [上手与排障指南](guides/getting-started-and-troubleshooting.md)：环境准备、三二进制构建、一键启动与高频报错排查。
2. [系统总览与宏观架构](architecture/overview.md)：Go 三二进制形态、43 表 SQLite 控制库与 JSONL v4 会话正文分工、核心领域关系与故障恢复。
3. [工程基础](architecture/engineering.md)：`go.work` + `pnpm` 仓库布局、技术栈版本、模块隔离边界、测试分层与完整命令表。
4. [全栈功能串联实战](guides/fullstack-feature-walkthrough.md)：以端到端需求为例，串通 Protobuf IDL、Go Service/DAL、`docs/openapi.json`、前端 `schema.d.ts` 与 Go E2E 测试。
5. [研发与测试 SOP](sop/development-and-qa.md)、[Go 后端与 CLI 工程规范](../server/AGENTS.md) 与 [DESIGN.md](../DESIGN.md)：立项到合入流程、分层验证与桌面端视觉交互规范。

## 全仓文档地图

### 1. 上手与实战指南（`docs/guides/`）
- [上手与排障指南](guides/getting-started-and-troubleshooting.md)：从零构建 `ello-server` / `ello` / `ello-node`、启动 Web 与 Electron 桌面端，以及端口/Token/模型常见报错排查。
- [全栈功能串联实战](guides/fullstack-feature-walkthrough.md)：一条全栈需求如何穿过 `idl/`、`server/biz/`、`docs/openapi.json`、`cli/internal/api/`、前端 Query/SSE 与 Playwright Go E2E。

### 2. 系统架构与工程（`docs/architecture/`）
- [系统总览与宏观架构](architecture/overview.md)：三二进制全景图、43 表控制库主干 ER 图、组合根装配、双存储职责与关键架构决策。
- [工程基础](architecture/engineering.md)：多模块目录、Go 1.25 / CloudWeGo / Electron 40 / React 19 技术栈、包边界、测试组织与完整命令表。

### 3. Agent 运行时工具箱（`docs/kernel/`）
- [Agent 循环与模型层](kernel/agent-loop.md)：领域无关的 `server/pkg/agent/`、多模型 Provider 抽象（OpenAI / Anthropic / Gemini）、ReAct 循环、重试策略与守护约束。
- [17 个内置工具参考](kernel/builtin-tools.md)：全部内置文件、检索、Shell、记忆、计划、Skill、子代理、后台任务与联网搜索工具的参数、安全沙箱与并发调度。
- [会话、上下文与记忆](kernel/session-context-and-memory.md)：JSONL v4（`<session_id>.v4.jsonl`）会话持久化、Token 预算与压缩（`pkg/agent/compaction`）、分层记忆与自动整理。
- [运行时、MCP 与扩展](kernel/runtime-and-extensions.md)：`server/pkg/agent/` 回调依赖注入、`pkg/agent/mcp` 官方 SDK 客户端、`pkg/agent/skill` 加载器与业务适配层 `biz/service/harness/`。

### 4. 控制面、执行节点与协议（`docs/backend/`）
- [控制面与服务架构](backend/control-plane.md)：`ello-server` 守护进程、Hertz 中间件链、11 域 DI 路由与 `biz/app` 装配、Run 调度与优雅停机。
- [多 Bot、Swarm 与工作流](backend/bots-swarm-and-workflows.md)：Bot 注册表与文件夹、工作项（`work_items`）、Bot 邮箱、Swarm 协作与原子 Fencing、定时与事件工作流。
- [工作区、Git 与 PTY 终端](backend/workspace-and-pty.md)：项目与 Worktree 管理、Git 差异与提交、代码评审评论、文件检索、文件监听（`pkg/watcher`）与真实 PTY 终端（`pkg/pty`）。
- [多引擎执行协议（Harness）](backend/harness-protocols.md)：Native / Claude / Codex / Agy 四种引擎的进程管理、输出解析、配额查询与线程增量同步。
- [控制面数据库 Schema 与 `goose` 管理](backend/database-schema-and-migrations.md)：43 张 SQLite 表分组说明、`WriterDB(1)` / `ReaderDB(4)` 双池、`goose` 嵌入式 Schema 管理与 `DBPair.SetOnCommittedChange` Outbox。
- [实时流式同步协议](backend/realtime-streaming-protocols.md)：Global Delta SSE（`/v1/events/stream` + 兜底 `/v1/events/changes` + `/v1/events/cancel`）、15 秒心跳、单会话 SSE 与 `gorilla/websocket` 协议细节。
- [受管浏览器、宿主桥接与无状态节点](backend/browser-and-host-bridge.md)：内置浏览器标签管理、人工接管状态机（`control_epoch`）、桌面宿主桥接与 `ello-node` 多主机执行节点。
- [本机 Internal Agent Bridge](backend/internal-agent-bridge.md)：默认 `127.0.0.1:0` 或 `unix://` UDS 隔离监听、单 Run 临时凭据与独立 `ello` CLI 的 48 条可执行子命令。
- [权限门禁与统一收件箱](backend/permissions-and-inbox.md)：四级权限策略、Shell AST 跨平台解析与安全放行、路径敏感度分级与 `inbox_items` 审批流转。
- [外部渠道连接器](backend/connectors.md)：连接器注册表、路由与白名单 ACL、外发队列（Outbox）幂等投递、飞书长连接与 GitHub 集成。

### 5. 前端与桌面端（`docs/frontend/` & `DESIGN.md`）
- [前端与桌面端架构](frontend/client-architecture.md)：`@ello/app` 模块分层、React 19 + React Compiler 1.0、单向依赖、状态边界与基础工程结构。
- [桌面端壳（Desktop）实现指南](frontend/desktop-electron.md)：Electron 40 主进程、`extraResources` 内置 `ello-server` + `ello`、受控 Token/HTTP/SSE/CDP 代理、原生 `WebContentsView` 与遮挡避让。
- [前端数据流与实时同步](frontend/data-flow-and-realtime-sync.md)：`ConnectionSession`、TanStack Query 缓存失效、Global Delta SSE 与单会话流式草稿对账。
- [核心交互功能实现指南](frontend/core-features-guide.md)：Bot 优先侧栏、多模态输入器、Mission Control、WebGL 终端（`@xterm/addon-webgl`）与 `@pierre/diffs` 代码差异工作台。
- [桌面端设计规范](../DESIGN.md)：视觉哲学、亮/暗双主题语义 Token、全部核心界面交互定稿、快捷键总表与自动化验收门禁。

### 6. 运维、配置、契约与测试（`docs/operations/`、`docs/sop/`、`docs/openapi.json`）
- [配置、错误码、可观测性与部署](operations/config-errors-and-observability.md)：YAML 与环境变量配置、96 项 `pkg/errno` 五位错误码、结构化日志与脱敏、OpenTelemetry / Langfuse v4 追踪、三平台部署模板与 Magpie 集成。
- [研发与测试 SOP](sop/development-and-qa.md)：立项到合入流程、CI 路径分流、Go `check_arch.sh` 与前端分层验证体系。
- [前端测试与调试手册](sop/frontend-testing-and-debugging.md)：Vitest（`.test.ts` / `.test.tsx`）、Storybook 10 双主题巡检、Playwright 离线冒烟与 Go 后端全栈 E2E 排错指南。
- [控制面 OpenAPI 3.1 契约](openapi.json)：由 `idl/public/*.proto` 经 `make openapi` 自动生成的公开 HTTP 接口契约。

## 按改动类型速查

| 你要修改的内容 | 先读这些文档 |
| --- | --- |
| 首次搭建环境、构建三二进制或排查报错 | [上手与排障指南](guides/getting-started-and-troubleshooting.md) |
| 完整落地一个前后端联动新功能 | [全栈功能串联实战](guides/fullstack-feature-walkthrough.md) |
| 整体边界、双存储职责、崩溃恢复或核心表关系 | [系统总览与宏观架构](architecture/overview.md) |
| 仓库目录、依赖升级、构建或校验命令 | [工程基础](architecture/engineering.md)、[Go 后端与 CLI 工程规范](../server/AGENTS.md) |
| ReAct 循环、多 Provider 模型调用或重试策略 | [Agent 循环与模型层](kernel/agent-loop.md) |
| 会话 JSONL v4、上下文压缩或记忆管理 | [会话、上下文与记忆](kernel/session-context-and-memory.md) |
| MCP 客户端、Skill 加载或 SDK 回调装配 | [运行时、MCP 与扩展](kernel/runtime-and-extensions.md) |
| 17 个内置工具的参数、调度或安全沙箱 | [17 个内置工具参考](kernel/builtin-tools.md) |
| `ello-server` 控制面、SQLite 双池或实时 SSE/WS 协议 | [控制面与服务架构](backend/control-plane.md)、[数据库 Schema 与 `goose` 管理](backend/database-schema-and-migrations.md)、[实时流式同步协议](backend/realtime-streaming-protocols.md) |
| 多 Bot、工作项、Swarm 协作或工作流 | [多 Bot、Swarm 与工作流](backend/bots-swarm-and-workflows.md) |
| 外部 Harness（Claude/Codex/Agy）、Internal Bridge 或 PTY/工作区 | [多引擎执行协议](backend/harness-protocols.md)、[本机 Internal Agent Bridge](backend/internal-agent-bridge.md)、[工作区、Git 与 PTY 终端](backend/workspace-and-pty.md) |
| 受管浏览器、宿主桥接或 `ello-node` 跨机执行 | [受管浏览器、宿主桥接与无状态节点](backend/browser-and-host-bridge.md) |
| 权限策略、Shell AST 解析或审批收件箱 | [权限门禁与统一收件箱](backend/permissions-and-inbox.md) |
| 外部渠道（飞书 / GitHub）收发与外发队列 | [外部渠道连接器](backend/connectors.md) |
| 前端架构、桌面端壳、SSE 同步或核心页面实现 | [前端与桌面端架构](frontend/client-architecture.md)、[桌面端壳实现指南](frontend/desktop-electron.md)、[前端数据流与实时同步](frontend/data-flow-and-realtime-sync.md)、[核心交互功能实现指南](frontend/core-features-guide.md) |
| 视觉 Token、布局对齐、组件交互或快捷键 | [DESIGN.md](../DESIGN.md) |
| YAML 配置、错误码、日志、Langfuse 追踪或部署模板 | [配置、错误码、可观测性与部署](operations/config-errors-and-observability.md) |
| 分支管理、PR 规范、测试门禁与前端调试 | [研发与测试 SOP](sop/development-and-qa.md)、[前端测试与调试手册](sop/frontend-testing-and-debugging.md) |

## 维护约定

- 文档只记录当前生效的设计目标、职责边界与不变量，不保留讨论过程或临时施工记录。
- 本地调研与草稿统一放在被 `.gitignore` 忽略的 `docs/research/`、`docs/.scratch/` 或 `design/mockups/` 中，绝不提交入库。
