# Ello 全仓文档总导航

本目录收录 Ello 全仓受 Git 追踪的产品与技术规范，共由 **33 篇 Markdown 文档**（1 篇总导航 + 13 篇纵向全栈业务模块规范 + 19 篇横向技术基础设施与工程 SOP）以及 **1 份自动生成的公开 HTTP 契约 [`openapi.json`](openapi.json)**（161 条路径 / 211 个操作 / 0 条 `/internal/` 路径）组成。

---

## 1. 横纵正交双轨架构

为保证**同一项业务规则、状态机或底层协议在全仓只维护唯一一份权威定义**，`docs/` 严格按纵向业务轴与横向基建轴正交划分：

```mermaid
flowchart TB
    Nav["docs/README.md（全仓文档总导航 · 1 篇）"]
    Nav --> Vertical["纵向业务轨：docs/product/01..13-*.md（13 篇全栈业务定稿规范）\n贯穿：界面布局与交互主链路 → 状态机与调用时序 → 领域模型与不变量 → API / SSE / CLI 契约"]
    Nav --> Horizontal["横向技术轨：docs/{guides,architecture,kernel,backend,frontend,operations,sop}/（19 篇技术基础设施）\n聚焦：三二进制拓扑、自研 pkg/agent 内核、SQLite 双池、SSE/WS 通道、四引擎协议、Electron 沙箱桥、配置与三层测试"]
    Nav --> Peripheral["外围专项规范\nDESIGN.md（视觉 Token / 动效 / 无障碍） · *AGENTS.md（分层与编码门禁） · skills/ello/（运行期 CLI 手册）"]
```

- **单向引用原则**：具体业务功能怎么交互、状态怎么流转、读写哪几张表、调哪些接口与 CLI，统一在 **`docs/product/01..13`** 纵向写透；横向 **19 篇**与外围 **`DESIGN.md`** 仅定义跨全局复用的底层机制与视觉/工程标准，触及具体业务时直接外链至对应 `docs/product/` 专篇，绝不双处重复抄写。
- **新人与 Agent 推荐起点**：先读 [本地快速上手与排障](guides/getting-started-and-troubleshooting.md) → [系统总览与宏观架构](architecture/overview.md) → [全栈开发实战](guides/fullstack-feature-walkthrough.md)，再通过下方两张速查表直达目标专篇。

---

## 2. 纵向轨：全栈业务模块定稿规范（`docs/product/` · 13 篇）

| 序号 | 文档专篇 | 覆盖的端到端业务与全栈契约边界 |
| :-: | :--- | :--- |
| **01** | [启动托管、连接配对与多机节点](product/01-startup-connection-and-multihost.md) | Electron 自动发现/拉起内置 `ello-server`、`~/.ello/run/server.json` 与 `18421` 默认端口、0-Bot 轻量 3 步就绪卡、`ello://pair` Ed25519 配对换发、在线 `4401` 踢线、`HostSwitcher` `/healthz` 实探、`devices` / `pairing` 表与 `ello-node` 边界 |
| **02** | [四栏壳层、左侧栏文件夹与全局导航](product/02-app-shell-sidebar-and-navigation.md) | `36px` 单层顶栏、四档视口自适应、路由切换后台保活与作用域隔离、`←/→` 历史导航栈、纯 Bot-First 左栏、置顶区、单层 `bot_folders`、左栏会话展示 4 条规则、`⌘K` 命令面板与全局快捷键注册表 |
| **03** | [未读体系、免打扰与原生桌面通知](product/03-unread-dnd-and-notifications.md) | 全端统一「未静音的未读会话数」口径、P0/P1/P2 三级提醒与 P0 穿透、手动/倒计时/跨午夜定时免打扰、Electron 原生通知（标明 Bot 纯名 + 真实摘要 + 点击直达会话或工作项）、macOS Dock 角标与跨端偏好同步 |
| **04** | [Bot 生命周期、原子提案卡与右侧检查器](product/04-bots-offer-and-inspector.md) | 统一单名制（零 `@` 前缀）、一屏新建、单一 `paused` 暂停态、带资产转交或孤儿清理的安全删除（无半死归档态）、服务端单事务原子 `Bot Offer`（明示待授权连接器 + 空闲自动唤醒）、右侧栏固定 `主页 \| 会话 \| 记忆 \| 设置` 四切页 |
| **05** | [四类会话、多模态输入器、压缩与时光倒流](product/05-sessions-composer-and-context.md) | `Home / Project / Delegation / Workflow` 生命周期与右分屏 `btw` 旁路合并、长汇报自然分段与 `N updates` 四域活动流、低干扰 `Needs you` 四态与 `34px` 底部锚条、跨 Bot 会话移交、粘贴图片与代码引用传输、`run_queue_items` 诚实队列与 `⇧⌘↩` 打断发送、`PromptContextTab` 实时透视、`/compact` 压缩与 `Rewind` 四引擎回退 |
| **06** | [工作项树、`Needs you` 拍板与全局总控台](product/06-work-items-needs-you-and-mission-control.md) | 3 层 `work_items` 树、5 态分组（含「已规划」`planned`）、上游取消自动解阻、5 道完成门禁与人类 `--force --reason` 强制完结、跨 Bot `work_item_shares`、评论与回复框 `56×56px` 附件缩略图预览、`Needs you` 四态单行提示与 `ItemDetailView` 吸底 `Replying to` 输入栏、总控台全 3 层 `needs_you` 顶层浮出 |
| **07** | [三层权限体系与对话流内联审批](product/07-permissions-and-inline-approvals.md) | `会话 > Bot > 全局默认` 三层权限继承（默认 `accept_edits`，支持恢复继承）、四档模式（`full_access` 四引擎真正全放行，受控三档执行 `AllowedRoots` 沙箱与 Shell AST 分级）、内联 `.security-surface` 审批卡、`args_hash` 校验、会话级记住放行与重启 `approval_resume` 续跑 |
| **08** | [分屏工作台、自动铺场、代码批注与真终端](product/08-bot-spaces-code-and-terminal.md) | 钉住最左 `Home` 的多标签 `1–2` 分屏与全页启动器、终端活进程关闭就地气泡与顶栏后台进程胶囊、全局 SSE `StageReadyBanner`、`acceptance` 默认租约与 4 档进程租约自动回收、Git 项目/Worktree 管理、行级 `code_comments` 原子展开送模型、Markdown 预览与真实附着 Agent PTY 的终端（`read`/`wait`/`kill`） |
| **09** | [内置浏览器、同屏自动化与人工接力](product/09-builtin-browser-and-handoff.md) | Electron `WebContentsView` 6-LRU 视口池、`~/.ello/worktrees/` 受管本地 HTML 安全预览、圈选截图批注随消息发送、`default` Profile 自动初始化、本机 `HostBridge` 优先同屏操控 `ello browser *`（含 `--out` PNG 落盘与 `dialog`）、接管归属提示条与下载放行确认条 |
| **10** | [跨 Bot 邮箱与 Swarm 任务编排](product/10-mailbox-and-swarm-orchestration.md) | 单发与 80ms 合批 `[mail:batch]` 投递解析、`status`/`--wake=false` 静默零幽灵会话、已注入邮件自动 `consumed`、`ello mail ask --wait` 180s 并发槽释放、无框委派流 `DelegationStreamRow` 与 `N updates` 活动流、Swarm 任务/围栏令牌与孤儿恢复、独立评审唤醒、`ello swarm cancel`、`expected_outputs` 产物校验、独占 `worktree_leases`、DAG 下游自动推进与 `ItemDetailView` 投影 |
| **11** | [两层记忆体系、`SOUL.md` 与记忆整理](product/11-layered-memory-and-tidying.md) | `Bot 记忆` + `项目共享记忆` 文件目录与 `os.Root` 沙箱（跨 Bot 通用规则归全局 `RULES.md`）、系统自动维护的只读索引 `MEMORY.md`、右栏单篇 Topic 管理与 `ello memory list/delete`、`SOUL.md` Diff 审批提案卡（`kind="soul_edit"`）与强 ETag 乐观锁、手动会话扫描整理回执、快照一键撤回（`undo`）与候选记忆确认晋升 |
| **12** | [定时/事件工作流、一次性等待与外部连接器](product/12-workflows-and-connectors.md) | Cron/Interval/Event 调度与会话真实完赛回写、`precheck_cmd` 门禁、GitHub 按 Bot 授权策略（`all` / `allowlist`）与五列调用审计日志表（`connector_audit_logs`）、GitHub Webhook `EventTrustContext` 防注入、本地 `ello github watch-pr` 按需 `ETag 304` 轮询与「等待中（一次）」、飞书白名单双向对话与 `outbox_items` 定时重试 |
| **13** | [全局设置 12 分区与用量统计中心](product/13-settings-and-usage.md) | 12 个设置分区的精确生效行为与存储归属（本机视图偏好 vs 服务端跨端同步配置，零假开关）、防休眠与长按 `⌘Q` 退出、`UsageDialog` 真实 Token 聚合 + `by_model` 参考估算费用 + 44 周活跃热力图、并发槽位与 AGY 外部配额监控 |

---

## 3. 横向轨：技术基础设施与工程 SOP（19 篇）

### 3.1 上手与全栈实战（`docs/guides/` · 2 篇）
- [本地快速上手、服务发现与排障指南](guides/getting-started-and-troubleshooting.md)：环境准备、三二进制编译、`~/.ello/run/server.json` 与 `18421` 服务发现/自启、四引擎接入与高频报错排查。
- [全栈开发实战：端到端消息链路与新功能交付流程](guides/fullstack-feature-walkthrough.md)：一条消息穿越双通道 SSE 与双存储的完整时序，以及从 `idl/` 到 `ello` CLI 与 GUI 的 8 步标准链路。

### 3.2 宏观架构与工程边界（`docs/architecture/` · 2 篇）
- [系统总览与宏观架构](architecture/overview.md)：`ello-server` / `ello` / `ello-node` 三二进制进程拓扑、44 张 SQLite 控制表 + JSONL v4 双存储分工、组合根装配停机顺序与跨进程容灾。
- [工程基础](architecture/engineering.md)：`go.work` + `pnpm` 多模块目录、技术栈版本、`check_arch.sh` 包依赖机械防线（子包内聚规范与薄入口约束）及全仓命令表。

### 3.3 领域无关 Agent 内核（`docs/kernel/` · 4 篇）
- [Agent 循环与模型层](kernel/agent-loop.md)：`server/pkg/agent/{loop,provider}` ReAct 执行循环、OpenAI / Anthropic / Gemini 官方 Go SDK 适配与双预算重试。
- [17 个内置基础工具](kernel/builtin-tools.md)：`server/pkg/agent/tools` 参数契约、只读并发批次与写操作串行屏障、`os.Root` 路径沙箱与输出截断。
- [JSONL v4 会话日志与上下文压缩](kernel/journal-and-compaction.md)：`<session_id>.v4.jsonl` DAG 记录格式、`pread` 随机读取、两阶段 Token 预算裁剪与 `pkg/agent/compaction` 压缩算法。
- [运行时回调、MCP 与技能加载器](kernel/runtime-and-extensions.md)：`pkg/agent` 宿主依赖注入接口、官方 `modelcontextprotocol/go-sdk`（stdio / HTTP）生命周期与四级 `SKILL.md` 发现优先级。

### 3.4 控制面、存储、协议与四引擎（`docs/backend/` · 5 篇）
- [控制面与服务架构](backend/control-plane.md)：`cmd/ello-server` 薄入口、`biz/app` 显式构造函数 DI、11 域路由装配、Hertz 中间件链与 `pack.NewStrictBinder()` 反走私绑定。
- [控制面数据库 Schema 与迁移机制](backend/database-schema-and-migrations.md)：`ncruces/go-sqlite3` WAL 显式读写双池（`WriterDB(1)` / `ReaderDB(4)`）、`WriteTx` + `SetOnCommittedChange` 单点有序 Outbox、`goose` 嵌入式迁移与 44 张表分域总表。
- [实时流式同步协议](backend/realtime-streaming-protocols.md)：30s 一次性流票据、Global Delta SSE、Per-Session SSE 20 类事件帧、终端与宿主桥接 WebSocket 控制帧（含 `4401` 在线踢线）与 `SecretRedactor` 实时脱敏。
- [本机 Internal Agent Bridge 与独立 CLI](backend/internal-agent-bridge.md)：`127.0.0.1:0` / `unix://` 物理隔离实例、单 Run 临时令牌签发与子进程环境注入、`ello` CLI（58 条内部路由 / 75 条可执行子命令）零服务端依赖架构与统一错误信封。
- [多引擎执行协议（Harness）](backend/harness-protocols.md)：`biz/service/harness/{core,native,claude,codex,agy,skills}` 四引擎子进程协议（`claude` `stream-json`、`codex app-server` JSON-RPC、`agy acp` ACP）与 `SessionHarnessThread` 增量同步。

### 3.5 前端与 Electron 桌面端基础设施（`docs/frontend/` · 3 篇）
- [前端与桌面端架构总览](frontend/client-architecture.md)：`@ello/app`、`@ello/desktop-contract`、`@ello/desktop-electron` 三包边界、React 19 + React Compiler 1.0 单向依赖与 6 个核心扁平 Zustand Store。
- [Electron 40 桌面端主进程与原生浏览器实现](frontend/desktop-electron.md)：`run/server.json` 服务发现与自启、双 Preload 沙箱桥、`safeStorage` 与 API 代理、`WebContentsView` 6-LRU 视口池、`~/.ello/worktrees/` 本地 HTML 安全预览、遮挡避让、`HostBridgeClient` 同屏联动与 Dock 角标/原生通知跳转。
- [前端数据流、强类型契约与双通道实时同步](frontend/data-flow-and-realtime-sync.md)：`idl -> openapi.json -> schema.d.ts -> openapi-fetch` 类型链、每主机独立 `QueryClient`、Global Delta SSE（含跨工作台 `workbench.command`）与单会话流式草稿落盘对账。

### 3.6 运维可观测性与研发测试 SOP（`docs/operations/` & `docs/sop/` · 3 篇）
- [配置、错误码、可观测性与部署](operations/config-errors-and-observability.md)：YAML/环境变量加载优先级、96 项 `pkg/errno` 五位错误码、结构化脱敏日志、OTel / Langfuse v4 追踪以及 Docker / launchd / systemd 部署模板。
- [研发流程、代码品质与三层真机验证 SOP](sop/development-and-qa.md)：独立 Worktree 分支流、Go 子包内聚与前端质量红线、测试卫生规范及 L1/L2/L3 三层真机验证标准。
- [前端与桌面端测试、隔离联调与排障手册](sop/frontend-testing-and-debugging.md)：7 种测试与联调模式、双进程独立端口桌面联调步骤及按症状直达根因的排障 Runbook。

---

## 4. 双轨速查跳转表

### 表 A：按你要修改的业务功能模块速查（纵向直达）

| 你要开发或排查的业务领域 | 首读纵向定稿规范（`docs/product/`） | 配套必看外围/横向文档 |
| :--- | :--- | :--- |
| 桌面冷启动自启、本机发现、`ello://pair` 配对、主机切换或 `ello-node` 接入 | [01 · 启动托管、连接配对与多机节点](product/01-startup-connection-and-multihost.md) | [Electron 桌面端实现](frontend/desktop-electron.md)、[控制面架构](backend/control-plane.md) |
| 四栏顶底栏、响应式折栏、`←/→` 历史、左栏 Bot 文件夹、`⌘K` 或全局快捷键 | [02 · 四栏壳层、左侧栏文件夹与全局导航](product/02-app-shell-sidebar-and-navigation.md) | [`DESIGN.md`](../DESIGN.md)、[前端架构总览](frontend/client-architecture.md) |
| 未读计数 SQL/前端口径、免打扰（DND）、P0 穿透、Dock 角标或桌面通知跳转 | [03 · 未读体系、免打扰与原生桌面通知](product/03-unread-dnd-and-notifications.md) | [Electron 桌面端实现](frontend/desktop-electron.md)、[前端数据流](frontend/data-flow-and-realtime-sync.md) |
| 新建/暂停/删除 Bot、资产转交、`ello bot create --offer` 提案卡或右侧四切页 | [04 · Bot 生命周期、原子提案卡与右侧检查器](product/04-bots-offer-and-inspector.md) | [内置 `skills/ello` 手册](../skills/ello/references/bots-and-items.md) |
| 四类会话、`btw` 旁路、粘贴图片/引用芯片、排队打断、Prompt 透视、`/compact` 或 `Rewind` | [05 · 四类会话、多模态输入器、压缩与时光倒流](product/05-sessions-composer-and-context.md) | [JSONL v4 与压缩算法](kernel/journal-and-compaction.md)、[多引擎执行协议](backend/harness-protocols.md) |
| 3 层工作项树、5 道完成门禁、`ello ask`、`Needs you` 时间线提问卡或全局总控台 | [06 · 工作项树、`Needs you` 拍板与全局总控台](product/06-work-items-needs-you-and-mission-control.md) | [`DESIGN.md`](../DESIGN.md)、[内置 `skills/ello` 手册](../skills/ello/references/bots-and-items.md) |
| 三层权限继承、`full_access` 放行、路径/Shell 安全拦截、内联审批卡或重启 `approval_resume` | [07 · 三层权限体系与对话流内联审批](product/07-permissions-and-inline-approvals.md) | [17 个内置工具沙箱](kernel/builtin-tools.md)、[`DESIGN.md` 安全面](../DESIGN.md) |
| Bot Space 分屏标签、`StageReadyBanner`、4 档进程租约、代码行批注、Markdown 预览或真 PTY 终端 | [08 · 分屏工作台、自动铺场、代码批注与真终端](product/08-bot-spaces-code-and-terminal.md) | [实时流式同步协议](backend/realtime-streaming-protocols.md)、[内置 `skills/ello` 手册](../skills/ello/references/space-and-browser.md) |
| 内置浏览器页签、受管工作树 HTML 预览、网页圈选批注、`ello browser *` 同屏操控或登录 `Handoff` | [09 · 内置浏览器、同屏自动化与人工接力](product/09-builtin-browser-and-handoff.md) | [Electron 桌面端实现](frontend/desktop-electron.md) |
| `ello mail` 单发与合批、`mail ask --wait` 并发槽、对话委派行或 `ello swarm` DAG/租约/验收回执 | [10 · 跨 Bot 邮箱与 Swarm 任务编排](product/10-mailbox-and-swarm-orchestration.md) | [内置 `skills/ello` 手册](../skills/ello/references/mail-and-swarm.md) |
| `Bot`/`Project` 两层记忆、只读 `MEMORY.md` 索引、`SOUL.md` ETag、记忆整理撤回或候选晋升 | [11 · 两层记忆体系、`SOUL.md` 与记忆整理](product/11-layered-memory-and-tidying.md) | [内置 `skills/ello` 手册](../skills/ello/references/memory-and-worktree.md) |
| Cron/Event 工作流、`ello github watch-pr` 轮询、「等待中（一次）」、飞书双向对话或 Outbox 重试 | [12 · 定时/事件工作流、一次性等待与外部连接器](product/12-workflows-and-connectors.md) | [配置、错误码与可观测性](operations/config-errors-and-observability.md) |
| 全局设置 12 分区、防休眠/长按退出、真实 Token 与按模型参考费用估算、热力图或 AGY 配额 | [13 · 全局设置 12 分区与用量统计中心](product/13-settings-and-usage.md) | [配置、错误码与可观测性](operations/config-errors-and-observability.md) |

### 表 B：按你要查阅的底层基础设施速查（横向直达）

| 你要触碰或查阅的底层设施 | 首读横向技术专篇 |
| :--- | :--- |
| 本地编译三二进制、隔离 `ELLO_HOME` 启动或排查环境报错 | [本地快速上手、服务发现与排障指南](guides/getting-started-and-troubleshooting.md) |
| 新增接口贯穿 `idl/ -> server/ -> openapi.json -> cli/ -> client/` | [全栈开发实战](guides/fullstack-feature-walkthrough.md)、[公开 OpenAPI 3.1 契约](openapi.json) |
| 三二进制进程职责、双存储架构或优雅停机恢复全景 | [系统总览与宏观架构](architecture/overview.md)、[工程基础](architecture/engineering.md) |
| 自研 `server/pkg/agent/` 循环、17 工具、JSONL v4、MCP 或 `SKILL.md` 加载 | [Agent 循环](kernel/agent-loop.md)、[17 个内置工具](kernel/builtin-tools.md)、[JSONL v4 与压缩](kernel/journal-and-compaction.md)、[运行时与 MCP](kernel/runtime-and-extensions.md) |
| Hertz 路由装配、`StrictBinder`、SQLite WAL 读写双池或 `goose` 44 表总览 | [控制面与服务架构](backend/control-plane.md)、[数据库 Schema 与迁移机制](backend/database-schema-and-migrations.md) |
| 流票据、Global/Session SSE 帧协议、WebSocket 控制帧或实时密钥脱敏 | [实时流式同步协议](backend/realtime-streaming-protocols.md) |
| 本机 Internal Agent Bridge 临时凭据注入或独立 `ello` CLI 75 条命令架构 | [本机 Internal Agent Bridge 与独立 CLI](backend/internal-agent-bridge.md) |
| Native / Claude / Codex (`app-server`) / Antigravity (`agy acp`) 底层协议适配 | [多引擎执行协议（Harness）](backend/harness-protocols.md) |
| 前端三包依赖边界、6 个 Zustand Store、Electron 沙箱 IPC 或 Query/SSE 对账 | [前端架构总览](frontend/client-architecture.md)、[Electron 40 桌面端实现](frontend/desktop-electron.md)、[前端数据流与实时同步](frontend/data-flow-and-realtime-sync.md) |
| 亮/暗语义颜色 Token、`.security-surface`、5 条视觉硬禁令或 Emil 动效覆盖曲线 | [桌面端设计规范 `DESIGN.md`](../DESIGN.md) |
| YAML 配置、96 项 `pkg/errno` 错误码、Langfuse v4 追踪或系统服务部署 | [配置、错误码、可观测性与部署](operations/config-errors-and-observability.md) |
| 分支与 PR 纪律、代码品质红线、L1/L2/L3 真机测试或桌面双进程排障 | [研发流程与三层验证 SOP](sop/development-and-qa.md)、[前端测试与调试手册](sop/frontend-testing-and-debugging.md) |
