# Ello

Ello 是**面向单人指挥官与多专家 Bot 协作的桌面工作台与无头控制面**。系统以单一有状态 Go 守护进程 **`ello-server`** 为核心，向上同时驱动零服务端依赖的命令行客户端 **`ello` CLI** 与 **Electron 40 + React 19** 薄投影桌面工作台，支持人类工程师在统一界面内编排多个具备独立人设（`SOUL.md`）、分层记忆（`MEMORY.md`）与专属工作树的命名 Bot，跨 Native、Claude Code、Codex 与 Antigravity 四类引擎并行推进软件研发、代码审阅、真 PTY 终端操作、自动化巡检与外部连接器协同。

---

## 系统架构概览

```mermaid
flowchart LR
  subgraph Surfaces["双面客户端投影"]
    GUI["Electron 40 + React 19 工作台 (@ello/desktop-electron + @ello/app)"]
    CLI["AX-First 命令行 (ello CLI · 25 一级入口 / 108 子命令)"]
  end

  subgraph Kernel["单一有状态控制面 (ello-server · 默认 127.0.0.1:18421)"]
    API["统一 /v1/* 控制面 (214 路径 / 267 操作 + Global/Session SSE + WS)"]
    Collab["多 Bot 协作运行时 (扁平 WorkItem · Mail · Delegate · EventWaits)"]
    Perm["三层权限引擎 + 9 类 Inbox 审批 + 5 级 Skills"]
    Storage["SQLite WAL 双池 (41 张表) + <sid>.v4.jsonl 会话日志"]
    API --> Collab
    API --> Perm
    Collab --> Storage
    Perm --> Storage
  end

  subgraph Execution["四类执行引擎与跨主机节点"]
    Native["进程内 Native (server/pkg/agent · 17 基础 + 5 域工具)"]
    External["外部引擎子进程 (claude · codex app-server · agy acp)"]
    Node["无状态远程节点 (ello-node · WS /v1/hosts/bridge)"]
    Connectors["外部连接器 (GitHub · 飞书 · QQ + 可靠 Outbox)"]
  end

  GUI <-->|"主进程 Uint8Array 代理 HTTP/SSE + 30s 票据 WS"| API
  CLI <-->|"单行紧凑 JSON + 35 码 RFC 9457"| API
  Collab --> Native
  Collab --> External
  API <--> Node
  Collab <--> Connectors
```

---

## 五大核心工程设计

1. **单一无头 Go 控制面与双存储内核（`ello-server`）**
   - 默认以 `~/.ello` 为数据根目录、监听 `127.0.0.1:18421` 并原子发布 `~/.ello/run/server.json` 服务发现文件；所有公开能力均由 `idl/public/` 下 **12 个 `.proto`** 生成统一的 **`/v1/*` 控制面**（`docs/openapi.json` 精确 **214 条路径 / 267 个操作 / 534 个 Schema**，0 条 `/internal/` 路径，另挂 `/healthz`、`/v1/events/cancel` 与 3 条 WebSocket 运行时路由）。
   - 控制元数据存于纯 Go SQLite（`ncruces/go-sqlite3/gormlite`，`CGO_ENABLED=0`），由单份规范迁移 `00001_init.sql` 定义 **11 个业务域共 41 张表**（32 种前缀 ULID），显式分离单写连接池 `WriterDB(1, _txlock=immediate)` 与并发只读池 `ReaderDB(4, query_only=1)`，并在不可重入 `WriteTx` 内原子写入 `change_events` 按严格单调序号驱动 Global Delta SSE；高频对话与工具输出顺序追加至 `$ELLO_HOME/sessions/<sid>.v4.jsonl`，通过 `session_nodes (byte_offset, byte_length)` 实现 `ReadAt` O(k) 随机分页读取。
   - 内置 `server/pkg/logger`（Zap + `lumberjack.v2` 双文件轮转 + 可选 OTLP 异步批推 + `[16]uintptr` 零分配 5xx 边界落栈 + `SecretRedactor` 全链路脱敏），所有 HTTP 响应统一回写 `X-Trace-ID`。

2. **进程内 Native 与三大外部 CLI 四引擎统一接入**
   - 同一套会话队列、三层权限引擎（`会话 > Bot > 全局`，4 档执行模式 + 嵌套 POSIX Shell 词法分析 + Go 1.25 `os.OpenRoot` 目录沙箱）与 5 级 `SKILL.md` 加载器（`builtin < plugin < personal < bot < project`）统一接管四类引擎：
     - **`native`**：进程内直跑领域无关的 `server/pkg/agent/` ReAct 循环（官方 OpenAI Chat/Responses、Anthropic、Gemini Go SDK，内置 17 个基础工具 + 5 个域控制工具 + 9 段式结构化压缩）；
     - **`claude`**：官方 `claude` CLI 双向 `stream-json` NDJSON 管道；
     - **`codex`**：官方 `codex app-server` 双向 JSON-RPC 2.0 长会话协议；
     - **`agy`**：`agy acp` 池化持久 ACP 子进程连接池与合规熔断器；
   - 外部子进程统一受跨平台 `proc.TreeGuard`（POSIX 进程组 / Windows Job Object）管控，取消或超时无孤儿进程残留。

3. **一切皆命名 Bot 的扁平协作与持久化事件运行时**
   - 平台不设匿名临时 Worker，所有任务均归属或委派给具名专家 Bot：
     - **严格扁平 `work_items`**：6 态生命周期（`planned` / `in_progress` / `needs_you` / `waiting` / `done` / `cancelled`），配结构化问答决策（`POST /v1/ask --wait` 等待期间自动让出并发槽）与共享产物仓 `$ELLO_HOME/items/<id>/artifacts/`；
     - **点对点 `Mail`**：6 类消息，幂等投递表去重，`status` 邮件永不唤醒收件方，`NO_REPLY` 自动静默抑制；
     - **受管 `Delegate`**：`active_dispatch_id` 原子单写围栏拦截过期派发写回（`409`），支持会话级模型覆盖、4 种续跑/`--fresh` 交接、可选 `worktree_leases` 读写锁，以及进程终止未证实前绝不提前放锁的 `503 session.stop_unknown` 强取消保护；
     - **持久化 `event_waits`**：覆盖委派结算、邮件回复、定时与 GitHub `watch-pr` 外部事件，通过 `ResolveMatchingInTx` 在业务变更同一 SQLite 事务内提前结算并作废超时闹钟，彻底杜绝双唤醒。

4. **零重依赖 AX-First `ello` CLI**
   - `cli/` 拥有物理隔离的 `cli/go.mod`（零 `server/` 依赖，仅依赖 `cobra` 与 `gojq`），提供 **4 域 / 25 个一级入口（17 命令组 + 8 直接命令） / 108 条可执行子命令**。
   - 严格履行 7 项面向自动化与 Agent 的硬契约：默认单行紧凑 JSON 输出、**7 档语义退出码（`0..6`）**、**35 个 `domain.reason` 错误码**的 14 字段扁平 RFC 9457 `stderr` 诊断、16 KiB 边界安全截断分页、`--fields` 投影、`--dry-run` 零网络演练、`--idempotency-key` 安全重试，以及内嵌离线 `openapi.json.gz`（`ello schema` / `ello api --jq`）、离线日志检索 `ello logs` 与 300ms 能力门控的 `ello skills get`。
   - 运行中 Agent 子进程仅获发内存态 6h 有效、物理限制仅限回环/UDS 访问的 `ert_*`（`agent_run` 角色，25 项最小 Scope，可调 100 个 RPC），越权调用宿主机管理命令立即 Fail-Closed 返回 `403 auth.host_token_required`。

5. **Electron 40 + React 19 薄投影桌面工作台**
   - `client/` 采用 `@ello/desktop-contract`（34 Invoke + 10 Event）、`@ello/desktop-electron`（Electron `40.10.6`，`--stage-electron` 仅内置 `ello-server` 与 `ello`，支持 `run/server.json` 自动发现与登录 Shell 自启、零外链 `preload-entry.cjs` 沙箱、全通道 `senderFrame === mainFrame` 校验、`DesktopApiProxy` 零 Base64 `Uint8Array` 直传）与 `@ello/app`（React `19.3.0` + React Compiler `1.0.0` + 14 个 Feature 包）三包结构。
   - 界面构建在纸墨无框双层空间（OKLCH `[data-bot-floor]` 底板 + `--paper` 圆角纸面，macOS `44px` 顶栏与 `54px` 红绿灯留白 `6px`）之上：支持**三层变焦工作区**（所有 Bot 画布 `/` ↔ 单 Bot **4 页签**概览 `/b/:botId` ↔ 单会话 1–4 格纯函数二叉树分屏 `/s/:sessionId` 且跨路由 `inert` 保活）、全局唯一「一叠（`LiveDeckOverlay`）」与 `around_seq` 原话定位、**全页 8 活跃分区设置**与 44 周用量热力图、左下角多供应商额度浮层、WebGL/`ghostty-web` 真 PTY 终端，以及 6-LRU 原生 `WebContentsView` 网页预览板（含四边取整 DIP 缩放、`250ms` JPEG 85 冻结帧避让与双层 `allowedLocalRoot` 本地 `.html` 围栏）。

---

## 桌面工作台核心快捷键

| 分类 | macOS | Windows / Linux | 功能说明 |
| :--- | :--- | :--- | :--- |
| **三层变焦与导航** | `⌘↑` / `⌘↓` | `Alt+↑` / `Alt+↓` | 在单会话 ↔ 单 Bot 四页签概览 ↔ 所有 Bot 画布之间逐级变焦 |
| | `⌘⇧H` / `⌘⇧L` | `Ctrl+Shift+H` / `Ctrl+Shift+L` | 直达所有 Bot 画布（`/`）或当前 Bot 概览（`/b/:botId`） |
| | `⌘[` / `⌘]` | `Alt+←` / `Alt+→` | 应用内历史后退 / 前进（一叠打开时后退键优先关闭一叠） |
| | `⌘B` / `⌘K` | `Ctrl+B` / `Ctrl+K` | 展收推开式侧栏 / `0ms` 瞬开全局命令面板与搜索 |
| | `⌘1–9` | `Ctrl+1–9` | 切换侧栏第 1–9 个 Bot |
| **会话与二叉树分屏** | `⌘N`（桌面）/ `⌘⇧O` | `Ctrl+N` / `Ctrl+Shift+O` | 新建会话 |
| | `⌘\` / `⌘J` | `Ctrl+\` / `Ctrl+J` | 开启或收起右侧分屏 / 打开或收起工作区真 PTY 终端 |
| | `⌘T` / `⌘W` | `Ctrl+T` / `Ctrl+W` | 新建子标签 / 关闭当前焦点工具分屏标签（主对话受保护不误关） |
| | `⌃1–9` | `Alt+1–9` | 切换当前分屏组第 1–9 个标签 |
| | `Alt+Shift+D` | `Alt+Shift+D` | 展开或收起底部实时委派胶囊列表 |
| **拍板、用量与全局控制** | `⌘⇧U` / `⌘U` | `Ctrl+Shift+U` / `Ctrl+U` | 跳往总控台待拍板工作项 / 打开设置内嵌用量统计（`/settings/usage`） |
| | `⌘,` / `⌘/` | `Ctrl+,` / `Ctrl+/` | 打开全页 8 分区设置（桌面）/ 弹出快捷键一览表 |
| | `⌘=` / `⌘-` / `⌘0` | `Ctrl+=` / `Ctrl+-` / `Ctrl+0` | 界面字号等比放大 / 缩小 / 复位默认 `14px` |
| | `F6` / `⇧F6` | `F6` / `Shift+F6` | 跨工作台地标区域循环切换键盘焦点 |

---

## 仓库多模块目录地图

```text
ello/
├── go.work             # Go 1.25 顶层工作区，编排 ./server 与 ./cli 双独立模块
├── Makefile            # 全仓构建、契约生成、静态门禁与 E2E 统一入口（根目录无 package.json）
├── idl/                # Protobuf 契约真源：public/（12 个 .proto：10 个业务 Service + 鉴权与基类）+ third_party/
├── server/             # Go 控制面与远程节点：
│   ├── cmd/            #   ello-server、ello-node（无状态）、idlgen、gen（GORM DAL）、archcheck（22 条门禁）
│   ├── biz/            #   app（DI 组合根）、dal（00001_init.sql 41 张表 + 双池 + .v4.jsonl）、service（12 域）、handler、middleware、pack、router
│   ├── pkg/            #   16 个领域无关基础包：agent/（loop/provider/tool/builtin/compaction/mcp/skill）、errno（35 码）、logger（Zap+OTLP）、safefs、proc、pty 等
│   └── tests/          #   integration/（11 份集成测试）与 live/（22 份编译双二进制 L1 真机回归）
├── cli/                # 独立 Go CLI（零 server/ 依赖）：cmd/ello、tools/skillgen、internal/{api,commands,output,schemadata,skillsdata,transport}
├── client/             # 前端 pnpm 工作区：packages/{desktop-contract, desktop-electron, app}（179 份单测、81 份 Story、10 份 Web E2E）
├── skills-src/         # 唯一手写技能源文件（由 skillgen 派生 skills/、server/.../bundled/、bundle.json.gz 与 released-digests.json）
├── skills/             # 生成的 ello 与 ello-help 官方技能存根
├── resources/skills/   # 单调只增的官方技能发布哈希表 released-digests.json
├── integrations/       # 外围插件（含 integrations/magpie 模型网关选择插件）
├── deploy/             # Docker（含本地 Langfuse v4 Compose）、macOS launchd 与 Linux systemd 部署模板
├── scripts/            # 编译版 Go 全栈 Web E2E（run-smoke.sh）、打包态 Electron 40 冒烟（run-electron-smoke.sh）与辅助脚本
├── docs/               # 33 篇技术文档（README 总导航 + features/ 13 篇特性方案 + 19 篇横向架构/SOP）与 openapi.json
├── DESIGN.md           # 前端纯视觉设计系统：纸墨无框几何、Light/Dark Token、视觉硬禁令、动效曲线与 6 项 UI 静态守卫
└── AGENTS.md           # 全仓顶层工程契约（配套 server/AGENTS.md、cli/AGENTS.md、client/AGENTS.md）
```

---

## 3 分钟本地编译与启动

### 1. 环境依赖
- **Go 1.25+**（`CGO_ENABLED=0`）、`golangci-lint 2.x`、`protoc`、`hz`
- **Node.js >= 22.18**（推荐 Node 24 LTS）与 **pnpm 10**

### 2. 编译与启动

```bash
# 1. 编译 ello-server / ello / ello-node 三二进制，并将 ello-server 与 ello 暂存进 Electron 资源目录
make build
bash server/script/build.sh --stage-electron

# 2. 安装前端依赖并一键拉起 Electron 40 桌面工作台（自动探测 ~/.ello/run/server.json 或托管自启 :18421）
pnpm --dir client install
pnpm --dir client desktop:dev
```

若只需纯浏览器联调，可在两个终端分别启动：

```bash
(cd server && go run ./cmd/ello-server serve --config conf/dev.yaml)
pnpm --dir client --filter @ello/app dev   # 浏览器打开 http://127.0.0.1:5173，连接 http://127.0.0.1:18421
```

### 3. 常用校验与回归命令

| 命令 | 说明 |
| :--- | :--- |
| `make check` | 全仓离线静态与单测总门禁（`go-check` 含 22 条 `archcheck` + `client-check` 含 179 份单测与 6 项 UI 守卫 + `magpie-check`） |
| `make openapi` | 从 `idl/public/*.proto` 生成 Go 路由/DTO、`docs/openapi.json`（214 路径 / 267 操作）与 CLI 内嵌契约 |
| `make storybook-check` | 6 路并发无头 Chromium 自动巡检全部 **81 份 `*.stories.tsx`** 在 Light/Dark 双主题下的渲染与 `axe-core` 无障碍合规 |
| `make app-go-e2e` | 动态端口 + 隔离 `ELLO_HOME` 运行对接真实编译版 `ello-server` + `MockOpenAIServer` 的 **10 份** Playwright Web E2E |
| `./scripts/run-electron-smoke.sh` | 打包态 Electron 40（`file://` 零 Vite）+ 编译版 `ello-server` 真实桌面窗口冒烟测试 |

---

## 文档导航

- [**全仓技术文档总导航（`docs/README.md`）**](docs/README.md)：**13 篇 `docs/features/` 全栈特性技术设计方案 + 19 篇横向底层架构与 SOP** 完整索引与按模块速查地图。
- **快速上手与开发实战**：[本地快速上手与排障指南](docs/guides/getting-started-and-troubleshooting.md) · [全栈开发实战（一条请求走读 + 8 步交付链路）](docs/guides/fullstack-feature-walkthrough.md)
- **架构、内核与控制面**：[系统总览](docs/architecture/overview.md) · [工程基础](docs/architecture/engineering.md) · [控制面与鉴权](docs/backend/control-plane.md) · [41 表数据库 Schema](docs/backend/database-schema-and-migrations.md) · [四大实时流协议](docs/backend/realtime-streaming-protocols.md) · [四引擎协议](docs/backend/harness-protocols.md) · [AX-First CLI 与技能架构](docs/backend/cli-ax-and-skills-architecture.md) · [35 码错误与日志可观测](docs/operations/config-errors-and-observability.md)
- **前端、桌面端与视觉设计系统**：[前端架构总览](docs/frontend/client-architecture.md) · [前端数据流与实时同步](docs/frontend/data-flow-and-realtime-sync.md) · [Electron 40 桌面端实现](docs/frontend/desktop-electron.md) · [**前端视觉设计系统（`DESIGN.md`）**](DESIGN.md)
- **研发门禁与分模块工程契约**：[研发流程与 L1/L2/L3 验证 SOP](docs/sop/development-and-qa.md) · [前端测试与排障手册](docs/sop/frontend-testing-and-debugging.md) · [`AGENTS.md`](AGENTS.md) · [`server/AGENTS.md`](server/AGENTS.md) · [`cli/AGENTS.md`](cli/AGENTS.md) · [`client/AGENTS.md`](client/AGENTS.md)
