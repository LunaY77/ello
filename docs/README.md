# Ello 全仓技术文档总导航

本目录集中维护 Ello 受 Git 追踪的全部技术设计文档与公开接口契约。`docs/` 下共包含 **33 篇 Markdown 文档**——由 **1 篇总导航（本文档）**、**13 篇纵向全栈特性技术设计方案（`docs/features/`）** 与 **19 篇横向底层架构及工程 SOP（`docs/{architecture,kernel,backend,frontend,operations,guides,sop}/`）** 组成——外加 **1 份由 `idl/public/*.proto` 自动生成的公开 HTTP 契约 [`openapi.json`](openapi.json)**（OpenAPI `3.0.3`，214 条路径 / 267 个操作 / 534 个 Schema / 0 条 `/internal/` 路径）。

仓库根目录另设项目门面 [`README.md`](../README.md)、纯前端 UI 视觉设计系统 [`DESIGN.md`](../DESIGN.md) 以及各级模块工程契约（[`AGENTS.md`](../AGENTS.md)、[`server/AGENTS.md`](../server/AGENTS.md)、[`cli/AGENTS.md`](../cli/AGENTS.md)、[`client/AGENTS.md`](../client/AGENTS.md)）。

---

## 1. 纵向特性与横向基建的正交分工

为了避免同一套状态机或表结构在多处重复抄写后互相失同步，全仓文档按**纵向特性轴**与**横向基础设施轴**正交切分：

```mermaid
flowchart TD
  Hub["docs/README.md (全仓技术文档总导航 · 1 篇)"]
  Features["纵向轨：docs/features/01..13-*.md (13 篇全栈特性技术设计方案)"]
  Infra["横向轨：docs/{architecture,kernel,backend,frontend,operations,guides,sop}/*.md (19 篇底层架构与工程 SOP)"]
  RootContracts["根目录视觉与工程契约：README.md · DESIGN.md · *AGENTS.md · docs/openapi.json"]

  Hub --> Features
  Hub --> Infra
  Hub --> RootContracts
```

- **纵向轨（`docs/features/` · 13 篇）**：按真实产品特性端到端打通。每一篇都把一件事从头讲到尾——**为什么要这么设计 → 前端/CLI 到控制面再到 SSE 的端到端主链路怎么跑 → 状态机与乐观锁/局部唯一索引怎么防并发竞态 → 读写 `00001_init.sql` 哪几张表与磁盘文件 → `/v1/*` 路由、SSE 事件与 `ello` CLI 契约是什么 → 关键工程取舍放弃了什么换来了什么**。
- **横向轨（`docs/{architecture,kernel,backend,frontend,operations,guides,sop}/` · 19 篇）**：抽离所有业务模块共同依赖的底层设施——三二进制进程隔离、自研 `server/pkg/agent/` 运行时内核、SQLite 41 表双池与 Outbox、四大实时流协议、四引擎子进程协议、AX-First CLI 与 `skillgen` 流水线、前端 3 包与 Electron 40 沙箱桥、35 码 RFC 9457 与 Zap + OTLP 日志、新人上手与 L1/L2/L3 验证纪律。
- **新进组工程师推荐阅读顺序**：
  1. [本地快速上手、多工作树隔离与排障指南](guides/getting-started-and-troubleshooting.md)（跑起本地环境）
  2. [系统总览与宏观架构](architecture/overview.md)（建立三二进制与双存储全局视图）
  3. [全栈开发实战：一条请求的端到端走读与 8 步标准交付链路](guides/fullstack-feature-walkthrough.md)（摸清改代码动哪几层）

---

## 2. 纵向轨：全栈特性技术设计方案（`docs/features/` · 13 篇）

| 编号 | 特性技术设计专篇 | 端到端覆盖范围（UI / CLI / `/v1/` / SQLite 表 / 并发控制） |
| :-: | :--- | :--- |
| **01** | [启动托管、配对与多机节点](features/01-startup-pairing-and-multihost.md) | `ManagedElloServerSupervisor` 服务发现（`~/.ello/run/server.json` / `:18421`）与登录 Shell 自启、`ello://pair` Ed25519 配对换发、`paired_devices` / `pairing_sessions` 表、WS `4401` 毫秒级吊销踢线、`HostSwitcher` 代际隔离切主机与无状态 `ello-node` |
| **02** | [应用壳层、三层变焦导航与全局快捷键](features/02-app-shell-navigation-and-shortcuts.md) | `--floor` 底板与 `--paper` 纸面壳层、`72px ↔ 272px` 推开式侧栏、`44px` 无框面包屑顶栏与 macOS `54px` 红绿灯校准、`/` ↔ `/b/:botId` ↔ `/s/:sessionId` 三层变焦、`SessionWorkbench` `inert` 保活、`bot_folders` 分组、`←/→` 历史栈、`⌘K` `0ms` 瞬开命令面板与全局键位表 |
| **03** | [未读计数、免打扰与原生桌面通知](features/03-unread-dnd-and-notifications.md) | `latest_seq` / `last_read_seq` 未静音未读会话口径、P0/P1/P2 注意力分级与 P0 穿透、手动/定时免打扰、macOS Dock 角标同步、Electron 原生通知点击唤醒定位会话或全局一叠 |
| **04** | [Bot 生命周期、原子创建提案与四页签概览](features/04-bots-lifecycle-offer-and-overview.md) | 统一命名单名制（零 `@` 前缀、`uq_bots_active_name_key` 局部唯一）、新建/暂停/带资产过户的安全删除、`POST /v1/bots/offer` 单事务原子创建提案、`$ELLO_HOME/bots/<id>/` 目录规范与 `/b/:botId` 四页签 `LiveBotOverviewPage`（`chats \| items \| memory \| about`） |
| **05** | [会话生命周期、多模态输入器与上下文管理](features/05-sessions-composer-and-context.md) | 5 类 `session_kind`（`home`/`project`/`btw`/`delegation`/`automation`）与 `uq_sessions_bot_home`、纯净多模态 `SessionComposer`、`auto/steer/queue` 运行队列（`runs` / `run_queue_items`）、右分屏 `/btw` 旁问分叉合并与晋升、跨 Bot 移交、`PromptContextTab` 透视、9 段式压缩与四引擎 `Rewind` |
| **06** | [扁平工作项、会话决策卡与全局一叠审阅台](features/06-work-items-decisions-and-deck.md) | 严格扁平 `work_items`（6 态、`p0..p3`，零层级树与硬阻塞依赖表）、评论与结构化 `ask_json`（`POST /v1/ask --wait` 释放并发槽）、产物仓 `$ELLO_HOME/items/<id>/artifacts/`、跨 Bot `work_item_shares`、对话流原位决策卡、全局唯一 `LiveDeckOverlay`（`around_seq` 原话切片 + `1.6s` `.ello-source-hit`）与 `MissionControlPage` 纯列表分诊台 |
| **07** | [三层权限引擎与统一内联审批](features/07-permissions-and-unified-approvals.md) | `会话 > Bot > 全局` 权限继承与 4 档执行模式（`ask`/`accept_edits`/`smart_auto`/`full_access`）、11 类动作分级与 `permission/shell` 嵌套 Shell 词法分析、9 种 `inbox_items` 状态机、`.security-surface` 内联审批卡、`args_hash` 防篡改校验与重启 `approval_resume` 续跑 |
| **08** | [分屏工作台、代码审阅与真 PTY 终端](features/08-workbench-code-and-terminal.md) | 每会话 1–4 格纯函数二叉树 `workbench-layout.ts`、4 类显式 File-Scope Root（`worktree`/`bot_workspace`/`item_artifacts`/`session_scratch`）与 `safefs` 沙箱、Git 项目与 Worktree 管理、`@pierre/diffs` 行级 `code_comments`、真 PTY 终端二进制 WS + WebGL 显式释放 / `ghostty-web` 双后端与 `ello open` / 后台自动铺场 |
| **09** | [网页预览板与外部自动化技能边界](features/09-web-preview-and-external-automation-skills.md) | Electron `WebContentsViewPool` + 6-LRU 保活、`scaleCssBoundsToDip` 四边取整、`250ms` JPEG 85 冻结帧避让、`allowedLocalRoot` 双层 `webRequest` 本地 `.html` 围栏、`ElectronDebuggerLease` CDP `1.3` 租约与 `HostBridge` 同屏 `control_epoch` 人工接力，以及重型跨站 Browser Use / 宿主机 GUI Computer Use 走外部 `ego-browser` / `cua-driver` Skill 的架构边界 |
| **10** | [跨 Bot 邮箱、受管委派与持久化事件等待](features/10-mailbox-delegation-and-waits.md) | 点对点 `bot_messages` + `mailbox_deliveries` 幂等投递（`status` 永不唤醒、`mail ask --wait`、`NO_REPLY` 静默抑制）、`delegation_tasks` + `delegation_dispatches`（`active_dispatch_id` 单写围栏、会话级模型覆盖、4 种续跑/`--fresh`、`worktree_leases`、`503 session.stop_unknown` 强取消）、底部 `LiveDelegationPill` 与单流 `LiveDelegationPeekPane`、以及 `event_waits`（`ResolveMatchingInTx` 同事务提前结算零双唤醒） |
| **11** | [两层记忆体系、`SOUL.md` 乐观锁与记忆整理](features/11-layered-memory-soul-and-tidying.md) | Bot 域与 Project 域两层记忆（自动生成索引 `MEMORY.md` 16-hex ETag + `memory/<topic>.md` 12-hex revision 与 4 类 Frontmatter）、`SOUL.md` 乐观锁与 `soul_edit` Diff 提案审批、`memory_tidy_runs` 扫描整理与 14 份快照一键 Undo |
| **12** | [自动化调度、`watch-pr` 与外部连接器](features/12-automations-watch-pr-and-connectors.md) | `automations` / `automation_runs` 4 类触发器、重叠/投递策略与 `precheck_cmd` 门禁、`POST /v1/github/watch-pr`（Webhook HMAC + ETag 轮询驱动 `github_object_snapshots` 与一次性 `external_event` 等待）、`connector/core` AES-256-GCM 密钥库、飞书/GitHub 适配、白名单/Bot ACL/审计日志与 6 态 `outbox_items` 可靠出站重试 |
| **13** | [全页八分区设置、用量统计与多供应商额度](features/13-settings-usage-and-provider-quota.md) | 全页 8 活跃侧栏分区（工作台 5 项 + 服务与用量 3 项）与 5 个向后兼容路由别名、本机 `localStorage['ello.prefs']` vs 服务端 `app_settings` 存储分工、`/settings/usage` 宽幅 `LiveUsageSection`（Token/参考成本聚合与 44 周热力图）及左下角 `LiveProviderQuota` 多供应商实时额度聚合浮层 |

---

## 3. 横向轨：底层架构、内核、前后端、运维与工程 SOP（19 篇）

### 3.1 宏观架构与工程边界（`docs/architecture/` · 2 篇）
- [系统总览与宏观架构](architecture/overview.md)：`ello-server` / `ello` / `ello-node` 三二进制拓扑、41 张 SQLite 控制表 + `.v4.jsonl` 双存储分工、单一 `/v1/` 控制面与跨进程优雅停机恢复。
- [工程基础](architecture/engineering.md)：`go.work` + `pnpm` 多模块目录布局、技术栈锁定版本、`check_arch.sh` 22 条机械架构门禁与全仓构建测试命令总表。

### 3.2 领域无关 Agent 内核（`docs/kernel/` · 4 篇）
- [Agent 循环与模型供应商适配](kernel/agent-loop.md)：`server/pkg/agent/{loop,provider}` ReAct 状态机、OpenAI（Chat + Responses）/ Anthropic / Gemini 官方 Go SDK 适配与重试护栏。
- [17 个内置基础工具与并发调度](kernel/builtin-tools.md)：`server/pkg/agent/{tool,builtin}` 12 个必注册工具 + 5 个条件注册工具契约（区分 `harness/native` 5 个域工具）、只读并发/写串行调度、`FileState` 冲突保护与 `os.OpenRoot` 路径沙箱。
- [会话 `.v4.jsonl` 日志与 9 段式上下文压缩](kernel/journal-and-compaction.md)：`<session_id>.v4.jsonl` 10 类记录格式、`session_nodes` 字节偏移 `ReadAt` O(k) 随机读取、崩溃尾部修复及两阶段修剪与 9 段式结构化 Checkpoint 压缩。
- [运行时回调端口、MCP 客户端与技能加载](kernel/runtime-and-extensions.md)：`pkg/agent` 零 `biz/` 依赖回调注入边界、官方 `modelcontextprotocol/go-sdk` 多 Server 生命周期管理与控制面 5 级 `SKILL.md` 沙箱发现（`builtin < plugin < personal < bot < project`）。

### 3.3 Go 控制面、数据库、实时流、引擎协议与 CLI（`docs/backend/` · 5 篇）
- [控制面装配、鉴权与路由架构](backend/control-plane.md)：`cmd/ello-server` 薄入口与 `biz/app` 显式构造函数 DI、3 类凭据映射 4 个规范角色（`local_admin`/`ui_client`/`execution_node`/`agent_run` 回环硬守卫）、`(ello.auth.route_auth)` 声明式中间件链、10 个业务 Service（214 路径 / 267 操作 + 5 条运行时路由）与 `pack.NewStrictBinder()`。
- [控制面数据库 Schema 与双池事务机制](backend/database-schema-and-migrations.md)：纯 Go `ncruces/go-sqlite3/gormlite` 显式读写双池（`WriterDB(1)` / `ReaderDB(4)`）、单引号词法脱敏 Dialector、不可重入 `WriteTx` + `writePublishMu` 有序 Outbox、单份规范迁移 `00001_init.sql` 与 11 域 **41 张表**完整字典。
- [四大实时流与控制帧协议](backend/realtime-streaming-protocols.md)：30s 单次流票据（4 通道）、Global Delta SSE（14 种事件 / 1024 回放环）、Per-Session SSE（20 种 `EventType` / 512 回放环 / 4 种 `ResyncReason`）、真 PTY 二进制+控制帧 WS（`4401`/`4403`/`4404`）与 HostBridge JSON-RPC 2.0 WS（8 项能力 + 50 MiB 产物上传）。
- [四大执行引擎（Harness）协议适配](backend/harness-protocols.md)：`native` 进程内内核、`claude` 双向 `stream-json`、`codex app-server` JSON-RPC 2.0、`agy acp` 持久池 + 熔断器、`proc.TreeGuard` 跨平台进程树强杀（POSIX 进程组 / Windows Job Object）与 `session_harness_threads` 线程映射。
- [AX-First `ello` CLI 与自包含技能编译架构](backend/cli-ax-and-skills-architecture.md)：独立 `cli/` 模块 4 域 / 25 个一级入口 / 110 条可执行子命令、7 项 AX 硬机制（紧凑 JSON / 7 档退出码 / 16 KiB 安全分页 / `--fields` / `--dry-run` / `--idempotency-key` / 离线 `ello schema` & `ello api --jq` + 300ms 能力门控）与 `skills-src` → `skillgen` 四路派生防漂移流水线。

### 3.4 配置、错误码与日志可观测（`docs/operations/` · 1 篇）
- [配置体系、35 码 RFC 9457、结构化日志与部署](operations/config-errors-and-observability.md)：YAML 与 `ELLO_*`/`OTEL_*` 环境变量优先级、`pkg/errno` 全部 **35 个** `domain.reason` 错误码与 14 字段扁平 `ProblemDetail`（全响应回写 `X-Trace-ID`）、Zap + `lumberjack.v2` 双文件轮转 + 可选 `otelzap` OTLP 异步导出 + `[16]uintptr` 零分配 5xx 边界落栈 + `SecretRedactor`、Langfuse v4 追踪及 Docker / launchd / systemd 部署。

### 3.5 前端与 Electron 40 桌面端（`docs/frontend/` · 3 篇）
- [前端与桌面端架构总览](frontend/client-architecture.md)：pnpm 三包边界、ESLint 单向依赖与 14 个 Feature 包出口、8 条注册路由（含单 Bot 4 页签与 8 活跃分区设置）、`Root.tsx` `SessionWorkbench` `inert` 保活、14 个 Zustand Store（8 全局 + 6 局部）与 `workbench-layout.ts` 二叉树分屏引擎。
- [前端数据流、强类型契约与双通道实时同步](frontend/data-flow-and-realtime-sync.md)：`idl/ -> openapi.json -> schema.d.ts -> openapi-fetch` 类型链、每主机 `epoch` 隔离 `ConnectionSession` + `QueryClient`、`change-sync-bridge.ts` 定向增量更新、`stream-buffer.ts` `rAF` 60fps 合帧、WebGL 显式释放与 `ghostty-web` 静默回退、`lib/errors.ts` 35/35 双语错误映射。
- [Electron 40 桌面端主进程、安全沙箱与网页预览板实现](frontend/desktop-electron.md)：`ManagedElloServerSupervisor` 服务发现与登录 Shell 自启（`before-quit` 先行注册 + `6,500ms` 排空）、macOS `44px` 顶栏与 `54px` 红绿灯留白 `6px`、双 Preload 零外链 `preload-entry.cjs` 与 34 Invoke / 10 Event `senderFrame === mainFrame`、`DesktopTokenStore` 6 元组缓存、`DesktopApiProxy` `Uint8Array` 零 Base64 直传、`WebContentsViewPool` 6-LRU + 四边取整 DIP + `250ms` JPEG 85 冻结帧 + `allowedLocalRoot` 双层本地围栏 + `ElectronDebuggerLease` CDP 租约。

### 3.6 上手实战与研发质量 SOP（`docs/guides/` & `docs/sop/` · 4 篇）
- [本地快速上手、多工作树隔离与排障指南](guides/getting-started-and-troubleshooting.md)：环境依赖、`make build`、`desktop:dev`、多 Worktree 端口与目录隔离、四引擎与 `ello-node` 接入、基于 `ello doctor` / `ello logs` 的症状排障决策树。
- [全栈开发实战：一条请求的端到端走读与 8 步标准交付链路](guides/fullstack-feature-walkthrough.md)：一条会话消息贯穿前后端与双存储的 14 步时序走读，以及从 `idl/public/*.proto` 到 CLI、前端 UI 与真机验证的 8 步交付清单。
- [研发流程、代码品味与三层真机验证 SOP](sop/development-and-qa.md)：独立 Worktree 分支流与 Conventional Commits、反过度防御代码品味、跨端测试卫生纪律、`check_arch.sh` 22 条静态门禁、可选 `go-test-cloud` 说明及 L1（22 份 `live_l1` + 10 份 Web E2E）/ L2 / L3（`run-electron-smoke.sh` + `verify-ello`）验证标准。
- [前端与桌面端测试、隔离联调与排障手册](sop/frontend-testing-and-debugging.md)：Vitest `node`+`jsdom` 双池 179 份单测与 6 项 UI 静态守卫、81 份 Storybook Light/Dark + `axe-core` 巡检、10 份 Web E2E、打包态无 Vite 桌面冒烟、双进程隔离联调与症状排障表。

---

## 4. 工程师速查地图：「按你要改的模块，先读哪两篇」

| 你准备动手修改的代码模块或排障目标 | 第 1 篇必读（机制或特性方案） | 第 2 篇必读（实现契约或门禁） |
| :--- | :--- | :--- |
| **新增一个跨前后端与 CLI 的完整业务功能** | [全栈开发实战（8 步链路）](guides/fullstack-feature-walkthrough.md) | [研发流程与三层真机验证 SOP](sop/development-and-qa.md) |
| **`idl/public/*.proto`、Hertz Handler、RBAC 角色/Scope 或 `agent_run` 权限** | [控制面装配、鉴权与路由架构](backend/control-plane.md) | [07 · 三层权限引擎与统一内联审批](features/07-permissions-and-unified-approvals.md) |
| **`00001_init.sql` 表结构、`gorm/gen` DAL、`WriteTx` 或 Outbox 广播** | [控制面数据库 Schema 与双池事务机制](backend/database-schema-and-migrations.md) | [Go 后端工程规范 `server/AGENTS.md`](../server/AGENTS.md) |
| **错误码 `pkg/errno`、Zap 日志、OTLP / Langfuse 导出或 `ello logs`** | [配置体系、35 码 RFC 9457、结构化日志与部署](operations/config-errors-and-observability.md) | [本地快速上手与排障指南](guides/getting-started-and-troubleshooting.md) |
| **自研 `server/pkg/agent/` 循环、17 个内置工具、MCP 或 `.v4.jsonl` 压缩** | [Agent 循环与模型层](kernel/agent-loop.md) · [17 个内置工具](kernel/builtin-tools.md) | [会话 `.v4.jsonl` 日志与压缩](kernel/journal-and-compaction.md) · [运行时与 MCP](kernel/runtime-and-extensions.md) |
| **`claude` / `codex app-server` / `agy acp` 外部引擎子进程、模型发现或额度** | [四大执行引擎（Harness）协议适配](backend/harness-protocols.md) | [13 · 全页八分区设置、用量统计与多供应商额度](features/13-settings-usage-and-provider-quota.md) |
| **Bot 新建/删除/提案卡、`/b/:botId` 四页签概览、`SOUL.md` 或两层记忆** | [04 · Bot 生命周期、原子创建提案与四页签概览](features/04-bots-lifecycle-offer-and-overview.md) | [11 · 两层记忆体系、`SOUL.md` 乐观锁与记忆整理](features/11-layered-memory-soul-and-tidying.md) |
| **对话流、TipTap 多模态输入器、运行队列、`/btw` 旁问或 `Rewind` 回退** | [05 · 会话生命周期、多模态输入器与上下文管理](features/05-sessions-composer-and-context.md) | [前端数据流与双通道实时同步](frontend/data-flow-and-realtime-sync.md) |
| **扁平 `work_items`、会话内决策卡、全局一叠 `LiveDeckOverlay` 或总控台** | [06 · 扁平工作项、会话决策卡与全局一叠审阅台](features/06-work-items-decisions-and-deck.md) | [前端视觉设计规范 `DESIGN.md`](../DESIGN.md) |
| **跨 Bot `Mail`、`Delegate` 委派编排、`worktree_leases` 或 `event_waits`** | [10 · 跨 Bot 邮箱、受管委派与持久化事件等待](features/10-mailbox-delegation-and-waits.md) | [AX-First CLI 与技能编译架构](backend/cli-ax-and-skills-architecture.md) |
| **Cron/Event 自动化、`watch-pr` 轮询/Webhook 或飞书/GitHub 连接器** | [12 · 自动化调度、`watch-pr` 与外部连接器](features/12-automations-watch-pr-and-connectors.md) | [配置体系、35 码 RFC 9457、结构化日志与部署](operations/config-errors-and-observability.md) |
| **`ello` CLI 子命令、`skills-src/**` 技能源文件或 `skillgen` 门禁** | [AX-First `ello` CLI 与自包含技能编译架构](backend/cli-ax-and-skills-architecture.md) | [独立 CLI 规范 `cli/AGENTS.md`](../cli/AGENTS.md) |
| **桌面壳层、侧栏/顶栏、三层变焦、颜色/动效 Token 或 Storybook 门禁** | [前端视觉设计规范 `DESIGN.md`](../DESIGN.md) | [02 · 应用壳层、三层变焦导航与全局快捷键](features/02-app-shell-navigation-and-shortcuts.md) |
| **会话二叉树分屏、代码 Diff 批注、WebGL/`ghostty-web` 终端或 `ello open`** | [08 · 分屏工作台、代码审阅与真 PTY 终端](features/08-workbench-code-and-terminal.md) | [前端与桌面端架构总览](frontend/client-architecture.md) |
| **Electron 主进程、服务自启、IPC 沙箱、二进制代理或 `WebContentsView` 预览板** | [Electron 40 桌面端主进程、安全沙箱与网页预览板实现](frontend/desktop-electron.md) | [09 · 网页预览板与外部自动化技能边界](features/09-web-preview-and-external-automation-skills.md) |
| **多主机配对切换、未读角标、免打扰或桌面端测试排障** | [01 · 启动托管、配对与多机节点](features/01-startup-pairing-and-multihost.md) · [03 · 未读与通知](features/03-unread-dnd-and-notifications.md) | [前端与桌面端测试、隔离联调与排障手册](sop/frontend-testing-and-debugging.md) |
