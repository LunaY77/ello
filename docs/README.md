# Ello 文档总览与导航

> **Agent 速查卡**
> - **唯一权威原则**：每个架构结论、接口契约或模块设计只保留一份权威文档，修改代码时同步更新。
> - **阅读起点**：新人与 Agent 先看 [系统总览](architecture/overview.md) 和 [工程基础](architecture/engineering.md)，再按任务直达对应专题。
> - **API 权威契约**：[openapi.json](openapi.json)（134 条路径 / 182 个操作，由 `make openapi` 自动导出）。
> - **UI 设计权威**：[DESIGN.md](../DESIGN.md)（亮/暗双主题语义 Token、组件交互定稿与视觉门禁）。
> - **研发流程**：[研发与测试 SOP](sop/development-and-qa.md)。

本目录收录 Ello 全仓被 Git 追踪的架构设计、模块契约、工具说明与研发规范。

## 推荐阅读顺序

1. [研发与测试 SOP](sop/development-and-qa.md)：工作空间布局、Issue/PR/CI 协作流、五层验证体系与前端质量门禁。
2. [系统总览与宏观架构](architecture/overview.md)：三层形态、36 表控制库与会话正文分工、核心领域关系、故障恢复与关键架构决策。
3. [工程基础](architecture/engineering.md)：仓库目录、Python/前端/桌面端技术栈、包依赖边界、测试分层与全部构建校验命令。
4. [DESIGN.md](../DESIGN.md)：桌面端视觉哲学、语义 Token 清单、全部核心界面交互定稿与自动化视觉验收标准。

## 目录结构与专题地图

### 1. 总览与工程（`docs/architecture/`）
- [系统总览与宏观架构](architecture/overview.md)：三层系统全景图、核心领域 ER 图、组合根、双存储职责与故障恢复。
- [工程基础](architecture/engineering.md)：仓库布局、技术栈版本、包边界、`Makefile` 命令与测试组织。

### 2. Agent 内核（`docs/kernel/`）
- [Agent 循环与模型层](kernel/agent-loop.md)：纯 Python 内核 `ello_agent`、无状态 OpenAI Responses API、ReAct 循环、重试策略与错误边界。
- [会话、上下文与记忆](kernel/session-context-and-memory.md)：JSONL v3 会话持久化、上下文裁剪与压缩（compaction）、记忆存储与索引注入。
- [运行时、环境与扩展](kernel/runtime-and-extensions.md)：`Environment` 端口与本机实现、Skill 发现与加载、任务注册与装配边界。
- [15 个内置工具参考](kernel/builtin-tools.md)：全部内置 coding、记忆、任务与检索工具的参数、输出与调度约束。

### 3. Ello 服务端与控制面（`docs/backend/`）
- [控制面与服务架构](backend/control-plane.md)：常驻进程 `ello serve`、SQLite 36 表控制面、Run 调度、Global Delta SSE 与 `/v1/*` 接口体系。
- [多 Bot、群聊、Swarm 与工作流](backend/bots-swarm-and-workflows.md)：Bot 管理、多 Bot 群聊（`bot_groups`）、工作项（`work_items`）、Swarm 派发、邮箱与定时/事件工作流。
- [权限门禁与统一收件箱](backend/permissions-and-inbox.md)：权限级别、Shell AST 安全放行规则、人工审批与 `inbox_items` 决策流转。
- [外部渠道连接器](backend/connectors.md)：连接器抽象、路由与白名单 ACL、外发队列（Outbox）幂等投递与飞书接入。

### 4. 前端与桌面端（`docs/frontend/`）
- [前端与桌面端架构](frontend/client-architecture.md)：`@ello/app` 模块分层、Global Delta SSE 同步、Zustand/Query 状态管理、桌面端壳（Desktop）与原生浏览器桥接。
- [桌面端设计规范](../DESIGN.md)：设计 Token、安全隔离面、核心界面交互、快捷键总表与自动化验收门禁。

### 5. 配置、运维与契约（`docs/operations/` & `docs/openapi.json`）
- [配置、错误码、可观测性与部署](operations/config-errors-and-observability.md)：`$ELLO_HOME/config.toml` 校验、五位错误码、Loguru 日志、Langfuse v4 OTLP 追踪、Docker/launchd/systemd 部署与 Magpie 集成。
- [控制面 OpenAPI 3.1 契约](openapi.json)：由 `make openapi` 从后端源码自动导出的唯一 HTTP 接口契约。

### 6. 研发流程（`docs/sop/`）
- [研发与测试 SOP](sop/development-and-qa.md)：立项到合入的 5 阶段流程、前端质量红线与五层验证体系。

## 按改动类型速查

| 你要修改的内容 | 先读这些文档 |
| --- | --- |
| 整体边界、双存储职责、崩溃恢复或核心表关系 | [系统总览与宏观架构](architecture/overview.md) |
| 仓库目录、依赖升级、构建或校验命令 | [工程基础](architecture/engineering.md) |
| ReAct 循环、模型请求、重试或图片输入 | [Agent 循环与模型层](kernel/agent-loop.md) |
| 会话 JSONL、上下文裁剪/压缩或记忆抽取 | [会话、上下文与记忆](kernel/session-context-and-memory.md) |
| 本地执行环境、Skill 机制或 SDK 嵌入 | [运行时、环境与扩展](kernel/runtime-and-extensions.md) |
| 15 个内置工具的参数、调度或行为 | [15 个内置工具参考](kernel/builtin-tools.md) |
| `ello serve` 控制面、HTTP/SSE 接口、外部 Harness 调度 | [控制面与服务架构](backend/control-plane.md)、[openapi.json](openapi.json) |
| 多 Bot、群聊、工作项、Swarm 协作或工作流 | [多 Bot、群聊、Swarm 与工作流](backend/bots-swarm-and-workflows.md) |
| 权限策略、Shell AST 放行或审批收件箱 | [权限门禁与统一收件箱](backend/permissions-and-inbox.md) |
| 外部渠道（飞书等）收发与外发队列 | [外部渠道连接器](backend/connectors.md) |
| 前端分层、SSE 缓存同步、状态管理或 Electron 桌面端壳 | [前端与桌面端架构](frontend/client-architecture.md) |
| 视觉 Token、布局对齐、组件交互或快捷键 | [DESIGN.md](../DESIGN.md) |
| `config.toml`、错误码、日志、Langfuse 追踪或部署模板 | [配置、错误码与可观测性](operations/config-errors-and-observability.md) |
| 分支管理、PR 规范、测试门禁与验收标准 | [研发与测试 SOP](sop/development-and-qa.md) |

## 维护约定

- 文档只记录当前生效的设计目标、职责边界与不变量，不记录讨论过程或已废弃的历史方案。
- 本地调研与临时草稿统一放在被 `.gitignore` 忽略的 `docs/research/`、`docs/.scratch/` 或 `design/mockups/` 中，绝不提交入库。
