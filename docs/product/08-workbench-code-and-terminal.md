# 会话分屏工作台、自动铺场、代码审阅与真终端规范

## 1. 业务背景与概念边界

多 Bot 并行研发时，每个会话各自操作不同的代码仓库、开发服务器、预览页面、旁路提问与委派队友。Ello 采用三层变焦导航（`/` 所有 Bot 画布 ↔ `/b/:botId` 单 Bot 概览页 ↔ `/s/:sessionId` 单会话工作台），在 `/s/:sessionId` 内提供每会话独立的 **`1–4` 格二叉树分屏工作台（`SplitWorkbenchCanvas`）**：将主对话、代码审阅器、Markdown 富预览、内置浏览器、真实系统终端、`/btw` 旁问、委派实时围观、会话对照与提示词透视统一纳入分屏布局。运行中的 Bot 与宿主机独立终端均可通过一级命令 `ello terminal` 启动受租约托管的 PTY 终端、探活就绪或将预览现场铺设到当前会话的分屏中，人类随时可在 GUI 中查看代码差异、添加行级批注或接管同一个后端 PTY 终端。

在资源生命周期上，**Git 工作树租约（`worktree_leases`）** 与 **进程级工作台租约（`proc.LeaseManager`）** 职责正交：
- **工作树租约（`worktree_leases`）**：持久化于 SQLite，控制哪个 Bot 会话或 Swarm 派发独占（`exclusive`）或共享只读（`shared_readonly`）某个 Git Worktree 目录，防止多智能体并发改写同一工作区。
- **进程级工作台租约（`LeaseLevel`）**：由服务端进程管理器按 `run`、`session`、`acceptance`、`manual` 四档生命周期追踪受管 PTY 子进程树与监听端口，到期或显式清场时终止整棵进程树，并经全局事件流联动关闭前端关联临时标签。

**功能范围**：
- **当前覆盖**：单会话 `1–4` 格二叉树自由分屏（`SplitWorkbenchCanvas`）、`LiveTopBar` 右侧工具栏（`SessionTopBarActions`，含代码/终端/浏览器/分屏开关与后台进程胶囊）、单会话极简态自动隐藏标签头、受保护主会话不可关闭与跨分屏零重建 Portal 保活、`/btw` 旁问面板（`LiveSideQuestionPane` / `SideQuestionPane`）、终端活进程关闭确认与后台保活切换、全局 SSE 驱动的跨工作台 `StageReadyBanner`、`ello terminal stage` 默认 `acceptance` 租约（含 `--no-open` 与返回 `browser_tab_id`/`reused`）、`ello terminal run|read|wait|kill|list|cleanup` 全生命周期与进程退出/会话归档租约自动回收、Git 项目接入与隔离 `Worktree` 管理（含纯 SQLite 总览 `ello worktree ps`、详情 `ello worktree show` 与三层自动项目定位）、左侧目录树与 Diff Hunk 审阅、行级 `code_comments` 随消息原子展开送入模型、Markdown 三态预览、真实附着 Agent PTY 的 `TerminalTab`（128 KiB 缓冲回放与人机接管）及端口探测胶囊（`TerminalPortPill`）。
- **明确边界**：分屏网格上限为 `4` 格，不做重型 LSP 代码补全与全量 IDE 编辑器，不在客户端内置 `node-pty` 双套终端进程，不在 CLI 暴露人类向交互式 `terminal attach`。

---

## 2. 界面布局与交互主链路

### 2.1 每会话 `1–4` 格二叉树分屏工作台与代码 Diff 批注

![单会话二叉树分屏工作台：左分屏为主会话与代码批注胶囊，右分屏为代码审阅与差异批注视图](./assets/p08-bot-space-split-code-diff.png)

1. **顶栏会话工具入口与后台进程胶囊（`LiveTopBar` + `SessionTopBarActions`）**：
   - `/s/:sessionId` 顶部为统一 `44px` `LiveTopBar`：左侧提供三层变焦面包屑（`所有 Bot / <Bot 纯名> / <会话标题>`）与前进/后退历史导航；右侧注入 `SessionTopBarActions`，依次提供**后台进程胶囊**（当前工作区存在活跃后台终端进程时展示活跃数与呼吸蓝点，点击弹出后台进程列表浮层，支持一键聚焦/重开终端、停止单个或全部进程）、快捷图标钮（打开代码浏览器、打开真终端 `⌘J`、打开内置浏览器、双栏分屏开关 `⌘\`）以及会话「⋯」菜单（三档过程折叠、重命名、在终端中继续、移交会话、返回父会话与停止子任务）。
   - 所有弹层与菜单展开时均对称调用 `useNativeBrowserOcclusion` 避让 Electron 原生浏览器视图，防止遮挡浮层。
2. **每会话 `1–4` 格二叉树自由分屏（`SplitWorkbenchCanvas`）**：
   - **单会话极简态**：当会话布局仅含 `1` 格且仅含受保护的主会话标签时，自动隐藏标签头，保持沉浸式全幅阅读。
   - **自由分屏与零重建保活**：打开任意工具标签（代码审阅、Markdown 预览、真终端、内置浏览器、`/btw` 旁问、委派围观、会话对照或提示词透视）后，支持拖放标签至任意分屏格的四缘（上/下/左/右）拆出最多 **`4` 格** 二叉树布局，或拖入同格合并标签；受保护的主会话标签在任何分屏形态下永不渲染关闭钮且永不可关闭。所有标签按恒定 `tabId` 经顶层 Portal 挂载，拖拽换位、调整分屏或切往全局路由（后台 `w-0 h-0 inert` 保活）均零重建不断流。
   - **跟手调宽与响应式退让**：分割线采用 `setPointerCapture` 实现 `0ms` 跟手拖拽（双击按 `220ms` 缓动复位 `50/50`），页头空白区双击或点击按钮支持单格最大化/还原；中屏（`960px` 紧凑态）临时收拢至最多 `2` 格且不覆写破坏底层 `3–4` 格布局树（拉宽即无损还原），窄屏（`720px`）下旁栏以带收起钮的可关闭浮层覆盖主会话。
   - **伴随上下文继承**：分屏中打开的代码页、终端、内置浏览器或 `/btw` 旁问自动绑定当前会话的 `session_id` 与 `worktree_id`，确保行级代码批注、网页截图与旁问结论精准回填至主对话。
3. **Git 项目接入与隔离 Worktree 管理**：
   - **项目接入**：支持注册本地目录（自动识别 Git 根、默认分支、嵌套子仓与关联 `gh` 账号；移除项目仅删控制面登记，绝不删磁盘源码）与异步远程克隆（`AddProjectDialog` 轮询 `/v1/projects/clone/:job_id` 直至完成或报错才切换状态）。
   - **Worktree 创建与同步**：通过命令面板、`Composer` 底部工作区菜单「新建 Worktree…」（统一打开 `CreateWorktreeDialog`）或设置页创建子工作树，统一托管在 `~/.ello/worktrees/<project>/<slug>/`；已删除目录名记入 `retired_worktree_names`，同名新建自动递增 `-2`/`-3` 后缀；创建与二次确认删除（可选同步删分支 `delete_branch`）后同时刷新 `bootstrap` 与 `worktrees(pid)` 缓存。
4. **左侧目录树、Diff Hunk 操作与行级代码批注（`CodeBrowserPanel`）**：
   - **左侧 `228px` 目录抽屉（`CodeTreeDrawer`）**：支持懒加载文件树（标注 `M`/`A`/`D` Git 变更状态）与 `ripgrep` 全文搜索（点击匹配行直跳对应文件行号）。
   - **源码 / Diff 双态与 Markdown 三态**：代码文件支持按 `--mode diff` 或「变更审查」直达 `@pierre/diffs` 差异态，提供单 Hunk 级 `Stage` / `Unstage` / `Discard`；`.md` 文件从任意入口（文件树、对话引用、终端路径或 CLI）打开默认进入带右侧目录大纲的 `MarkdownRichPreview`（顶栏单层切换 `预览 | 源码 | Diff`，接入标准 `mermaid` 渲染与工作区相对路径图片二进制读取）。
   - **行级批注原子送模**：在源码或 Diff 新增/删除侧拖选或 `Shift + 点击` 行号按 `C` 保存 `code_comments(status='open')`（若当前处于未落盘新会话草稿，先自动建会话再落盘批注）；`Composer` 顶部仅渲染唯一一份数据库批注芯片，且仅含代码批注或 `⌘L` 行引用即可直接点击发送。发送消息时携带 `code_comment_ids`，服务端在同一写事务内将批注展开为带文件路径、行范围、Diff 侧别与代码上下文的结构化片段拼入模型输入，并将批注状态原子更新为 `sent`。

### 2.2 `/btw` 旁问、真实后端 PTY 终端与跨工作台铺场提醒

![单会话分屏工作台与真实后端 PTY 终端：顶栏快捷工具入口、后台进程状态与右分屏实时 PTY 终端及端口探测胶囊](./assets/p08-launcher-and-live-pty-terminal.png)

1. **会话内 `/btw` 旁问面板（`LiveSideQuestionPane` / `SideQuestionPane`）**：
   - 在对话中发起 `/btw` 或从消息节点拉起旁问，于分屏格打开 `--paper-inset` 轻底色的独立旁问面板，支持就地多轮追问而不打断主会话上下文。
   - 顶栏单行提供 **「转成会话」**（晋升为独立持久化会话）与 **「带回结论」**（将结论折回主线对话流并持久化注入后续模型上下文；旁问仍在流式生成或遇到并发冲突时自动禁用并给出清晰中文提示）。
2. **真实附着后端 PTY 的终端与端口胶囊（`TerminalTab`）**：
   - **同源附着与历史回放**：当标签携带通过 `ello terminal run` 或 `ello terminal stage` 创建的 `terminal_id`（`term_<ULID>`）时，`TerminalTab` 直接申请 `channel="terminal"` 的 30 秒一次性流票据并连接该已有后端 PTY，先完整回放最近 `128 KiB` 环形输出缓冲，再进入实时双向输入——人类可随时查看服务日志、输入交互命令或按 `Ctrl+C` 接管。
   - **跨切页保活、活进程关闭保护与多窗格**：`pty-pool` 在标签切走或路由切换时保持 WebSocket 连接与输出缓冲不断连（按需释放后台闲置 WebGL 上下文）；单标签内支持 `⌘D` 左右、`⇧⌘D` 上下拆出最多 `4` 个窗格，按 `⌘F` 呼出右上角紧凑查找条。关闭含运行中前景进程或附着后端 PTY 的终端标签时，弹出明确确认对话框（默认聚焦取消），区分 **「仅关标签」**（保持后端进程继续运行并收纳至顶栏「后台进程」胶囊，随时一键重开聚焦）与 **「终止并关闭」**（立即终止进程组并释放租约）；进程自然退出后底部展示退出码与一键「重启」条（`TerminalExitBanner`），同时服务端自动清理该终端对应的已退出租约。
   - **端口自动探测胶囊（`TerminalPortPill`）**：后端 `PortScanner` 围绕终端进程树（同时覆盖绑定真实 `worktree_id` 与未绑工作树 Bot 的 `botws_<bot_id>` 合成工作区）探测本机回环 TCP 监听端口，终端顶栏浮现 `localhost:<port>` 胶囊（超出 3 个收纳为 `+N` 下拉），点击即在分屏打开或同源复用内置浏览器预览。
3. **跨工作台非打断自动铺场（`StageReadyBanner`）**：
   - 调用 `ello terminal stage` 完成服务启动与就绪探活后，服务端通过 **Global Delta SSE（`/v1/events/stream`）** 与关联会话流同步广播 `workbench.command`。
   - 前端基于当前活跃路由判定焦点礼仪：若用户当前正停留在该目标会话工作台，直接在分屏中铺出预览页与后台终端；若用户正在其他 Bot 概览、其他会话、全局总控台、自动化或设置页，后台静默挂载好目标分屏标签并在顶栏浮出 `8 秒` 自动收起（悬停暂停）的 `StageReadyBanner`（文案格式：`<Bot 纯名> 已准备好「<标题或地址>」 [切过去查看]`，零 `@` 前缀）。
   - 当租约到期回收或执行 `ello terminal cleanup` 时，服务端广播 `workbench.command(action="cleanup_lease", lease_id)`，前端 `closeTabsByLease` 自动关闭关联的临时终端与预览标签。

---

## 3. 状态流转与端到端调用时序

### 3.1 四档进程租约与代码批注状态机

```mermaid
stateDiagram-v2
    state "进程级工作台租约 (proc.LeaseManager)" as LeaseSM {
        [*] --> probing: ello terminal run / stage (启动 PTY 子进程树)
        probing --> active: 端口 / HTTP 2xx-3xx / 输出正则探活通过
        probing --> rolled_back: 探活超时或进程提前退出 (自动终止进程树)

        active --> reclaimed_run: level=run 且当前 Agent Run 结束 (ReclaimForRun)
        active --> reclaimed_session: level=session 且会话归档或关闭 (ReclaimForSession)
        active --> reclaimed_acceptance: level=acceptance 且关联 WorkItem 完结或空闲满 2h (ReclaimForItem / TTL)
        active --> reclaimed_manual: 显式调用 ello terminal cleanup 或服务停机 (ReclaimLease / ReclaimAll)

        reclaimed_run --> [*]: 进程组/JobObject 回收 + 发射 cleanup_lease 关标签
        reclaimed_session --> [*]: 进程组/JobObject 回收 + 发射 cleanup_lease 关标签
        reclaimed_acceptance --> [*]: 进程组/JobObject 回收 + 发射 cleanup_lease 关标签
        reclaimed_manual --> [*]: 进程组/JobObject 回收 + 发射 cleanup_lease 关标签
    }

    state "行级代码批注 (code_comments)" as CommentSM {
        [*] --> open: 代码或 Diff 选行保存草稿
        open --> open: 编辑正文或行号范围 (revision + 1)
        open --> sent: 随会话消息发送 (原子展开代码片段入 Prompt)
        sent --> resolved: 人类或审阅确认已处理
    }
```

### 3.2 `ello terminal stage` 跨工作台铺场、PTY 真实附着与租约清场时序

```mermaid
sequenceDiagram
    participant Agent as Bot Run (ello terminal stage)
    participant Server as ello-server (Workbench & LeaseManager)
    participant PTY as Managed PTY & PortScanner
    participant SSE as Global Delta SSE (/v1/events/stream)
    participant UI as Electron / Web UI (SessionWorkbench)

    Agent->>Server: POST /v1/workbench/stage (cmd, wait_port=5173, url?, lease="acceptance")
    Server->>Server: 缺省 url 时由 wait_port/wait_http 自动推导 http://127.0.0.1:5173
    Server->>PTY: 创建受管 PTY (term_ULID, 剥离宿主敏感环境变量) + 绑定 Lease(acceptance, TTL=2h)
    Server->>PTY: 轮询本机回环 TCP/HTTP 就绪探针 (失败则立即回滚杀进程树)
    PTY-->>Server: 探活通过 (PID, port=5173, 写入 128KiB 环形缓冲)
    Server-->>SSE: 广播 workbench.command (action="open_tab", tab_kind="terminal"|"browser", bot_id, session_id, lease_id, terminal_id, url)
    Server-->>Agent: 返回 lease_id, terminal_id, resolved_url

    SSE-->>UI: workbench-command-dispatcher 按当前活跃路由分发
    alt 用户当前位于目标会话工作台
        UI->>UI: 直接在 SplitWorkbenchCanvas 分屏挂载 BrowserTab(url) 与 TerminalTab(terminal_id)
    else 用户位于其他 Bot 或全局页面
        UI->>UI: 后台写入目标会话分屏状态 + 顶栏弹出 StageReadyBanner
        UI->>UI: 用户点击「切过去查看」跳转目标 Bot 与会话
    end

    UI->>Server: POST /v1/auth/stream-ticket (channel="terminal", resource_id=terminal_id)
    Server-->>UI: 返回 30s 一次性 ticket
    UI->>PTY: WebSocket GET /v1/terminals/:tid/ws?ticket=...
    PTY-->>UI: 首帧重放 128KiB 历史输出 + 发送 replay_done + 双向实时 PTY 流

    Note over Agent,UI: WorkItem 关单 / 空闲满 2h / 显式 ello terminal cleanup
    Server->>PTY: 按进程组 (Unix) / Job Object (Windows) 终止进程树并释放端口
    Server-->>SSE: 广播 workbench.command (action="cleanup_lease", lease_id)
    SSE-->>UI: closeTabsByLease 自动关闭关联临时终端与浏览器标签
```

---

## 4. 核心领域模型与字段关系

### 4.1 实体关联结构

```mermaid
erDiagram
    PROJECTS ||--o{ BOT_PROJECTS : "1:N 授权访问"
    PROJECTS ||--o{ WORKTREES : "1:N 隔离工作树"
    PROJECTS ||--o{ RETIRED_WORKTREE_NAMES : "1:N 历史目录名防撞"
    WORKTREES ||--o{ WORKTREE_LEASES : "1:N 目录读写租约"
    WORKTREES ||--o{ CODE_COMMENTS : "1:N 行级代码批注"
    SESSIONS ||--o{ CODE_COMMENTS : "1:N 待发/已发批注"

    PROJECTS {
        string id PK
        string name
        string root_path UK
        string host_id "默认 local"
        int is_git_repo
        string default_branch
        int revision
    }
    WORKTREES {
        string id PK
        string project_id FK
        string path UK
        string branch
        string base_branch
        int is_primary "主工作树禁止删除"
        string owner_bot_id FK
        string sleep_state "active | sleeping"
        int revision
    }
    WORKTREE_LEASES {
        string worktree_id PK "联合主键 & FK 指向 worktrees.id"
        string holder_key PK "dispatch:{id} 或 session:{id}"
        string holder_dispatch_id FK
        string holder_session_id FK
        string mode "exclusive | shared_readonly"
        string acquired_at
        string expires_at
    }
    CODE_COMMENTS {
        string id PK
        string session_id FK
        string project_id FK
        string worktree_id FK
        string file_path
        string commit_sha
        int start_line
        int end_line
        string side "file | new | old"
        string body
        string status "open | sent | resolved"
        int revision
    }
```

### 4.2 四档进程租约（`proc.LeaseLevel`）与工作台标签契约

| 租约级别 | 默认适用入口 | 自动回收触发条件 | 前端标签联动行为 |
| :--- | :--- | :--- | :--- |
| `run` | `ello terminal run` | 当前 Agent `Run` 进入任意终态（`completed` / `failed` / `cancelled`）立即触发 `ReclaimForRun` | 发射 `cleanup_lease`，自动关闭挂有该 `lease_id` 的临时标签 |
| `session` | 长会话伴随后台服务 | 所属 `Session` 被归档、重置或删除时触发 `ReclaimForSession` | 同上；会话存续期间跨轮次保留进程与终端连接 |
| `acceptance` | **`ello terminal stage` 默认值** | 绑定的 `WorkItem` 进入 `done`/`cancelled`（`ReclaimForItem`），或无交互空闲满 **`2 小时`**（`ReclaimExpiredAcceptance`） | 保障 Bot 结束当前轮次后人类仍能从容验收现场，验完关单即自动清场 |
| `manual` | 显式传 `--lease manual` | 仅在显式调用 `ello terminal cleanup` 或 `ello-server` 进程退出（`ReclaimAll`）时回收 | 人类手动关闭标签时提示「仅关标签」或「终止并关闭」 |

### 4.3 核心领域不变量

1. **目录沙箱与跨平台路径防逃逸**：工作树内一切文件树遍历、搜索、读写与本地图片加载必须先剥离 Windows 扩展前缀（`\\?\`、`\\.\`），拒绝驱动器相对路径（`C:foo`）、NTFS ADS（`::$DATA`）、尾部点空格与保留设备名，并通过 `os.Lstat` 拦截重解析点/目录联接点（NTFS Junction）与 Go 1.25 `os.OpenRoot` 锁定在当前 `worktree.path` 内；禁止访问 `.git`/`.hg`/`.svn`/`.jj` 元数据目录，单文件文本读取与 Diff 上限 `2 MiB`。
2. **休眠与删除顺序不变量**：主工作树（`is_primary = 1`）永久禁止删除；子工作树存在活跃运行、脏工作区、未推送提交或他人持有的有效租约时默认拒绝删除（除非显式强制）。`SleepWorktree` 必须先在数据库 CAS 落盘 `sleep_state = 'sleeping'`，再关闭该工作树名下全部 PTY 终端与文件监听器；`HandoverWorktree` 在移交 `owner_bot_id` 与会话时必须原子释放或迁移关联 `worktree_leases`。
3. **终端环境脱敏与整树回收**：后端派生任何 PTY 子进程前，必须清洗父进程中的控制面 `ELLO_API_TOKEN`、设备令牌、连接器密钥与模型 API Key；全局活跃 PTY 上限 `64` 个、单工作树上限 `16` 个；进程回收在 Unix 走独立进程组信号（`SIGTERM` → `3s` 宽限 → `SIGKILL`），在 Windows 走 Job Object 句柄（避免持有写回压锁执行杀进程组）。
4. **探活回环限制**：`--wait-http` 与 `--wait-port` 仅允许探测本机回环地址（`127.0.0.1` / `localhost` / `::1`），严禁借就绪探针发起 SSRF 探测内网其他主机或公网地址。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 工作台与隔离工作树统一 `/v1/` 接口（宿主与 `RoleAgentRun` 共用）

- **工作台铺场、终端生命周期、导航与清场**：
  - `POST /v1/workbench/stage`：请求 `{ cmd: string, url?: string, wait_port?: int, wait_http?: string, wait_pattern?: string, timeout_seconds?: float, lease?: "acceptance" | "session" | "run" | "manual", no_open?: bool, item_id?: string, split?: "right" | "current", reuse_origin?: bool, focus?: bool, title?: string, summary?: string, cwd?: string }`（省略 `url` 时由 `wait_port` 或 `wait_http` 自动推导；`lease` 缺省为 `"acceptance"`；返回真实托管的 `browser_tab_id` 与同源复用标记 `reused`，传 `no_open=true` 时仅登记后台服务与标签句柄而不强制前台弹出 UI）。
  - `POST /v1/workbench/terminals/run`：启动受管 PTY 并下发 `terminal_id`（支持 `wait_exit`、`tail_lines` 返回 `exited`、`exit_code`、`command_ok`（`exit_code == 0`，独立于顶层 RPC `ok: true`）、`tail_output` 与 `ack_status`（无 UI 订阅者或无头态为 `headless_ready`，桌面 UI 已应用布局为 `layout_applied`）；`lease` 缺省为 `"run"`，`reuse` 默认 `false`）。
  - `GET /v1/workbench/terminals/read`：按 `terminal_id` 与 `lines` 读取活跃或刚退出终端的实时状态与尾部输出（`alive`、`exit_code`、`output`、`truncated`）。
  - `POST /v1/workbench/terminals/wait`：阻塞等待目标终端满足输出正则（`wait_pattern`）、本地端口（`wait_port`）、HTTP 探活（`wait_http`）或进程退出（`wait_exit`），返回 `matched`、`alive`、`exited`、`exit_code`、`command_ok` 与尾部输出。
  - `POST /v1/workbench/terminals/kill`：立即终止目标终端进程组并原子释放关联租约与端口（返回 `killed`、`released_lease_ids`、`released_ports`）。
  - `POST /v1/workbench/file/open`：打开工作区文件（支持 `line` 与 `mode: "preview" | "source" | "diff"`）。
  - `POST /v1/workbench/browser/open`：在分屏打开受管预览地址或工作树本地 `.html`（同步返回托管 `browser_tab_id` 与 `reused`）。
  - `POST /v1/workbench/focus`：对应 `ello open`，校验实体存在与调用方作用域后经 Global SSE 下发 `ui.navigate` 指令（`RoleAgentRun` 无条件强制 `focus=false`）并等待可选 `/v1/workbench/ack`。
  - `GET /v1/workbench/list`（查询时同步检查并自动回收已自然退出进程的僵尸租约；默认隐藏已退出终端并在 `exited_hidden_count` 汇报隐藏数，传 `include_exited=true` / `--all` 显示全量终端）与 `POST /v1/workbench/cleanup`（按 `lease_id` 或 `all_owned=true` 终止进程、清理已退出终端记录返回 `report.pruned_exited_terminals` 并下发前端关标签事件）。
- **项目枚举与隔离工作树管理**：
  - `GET /v1/projects`、`GET /v1/worktrees/ps`、`GET /v1/projects/:pid/worktrees`、`POST /v1/projects/:pid/worktrees`（默认 `create_branch=true` 并写入一致的 `holder_key` 租约前缀）、`POST /v1/worktrees/:wid/handover`、`POST /v1/worktrees/:wid/release`；未绑定具体项目的会话调用 `ello worktree list` 时自动经 `GET /v1/projects` 枚举关联项目并汇总其工作树。

### 5.2 Public Control Plane（供桌面端 / Web / 人类 CLI 调用）

- **项目与工作树**：
  - `POST /v1/projects`、`POST /v1/projects/clone`、`GET /v1/projects/clone/:job_id`、`GET /v1/projects/:pid/worktrees`、`POST /v1/projects/:pid/worktrees`、`DELETE /v1/worktrees/:wid`、`POST /v1/worktrees/:wid/sleep`、`POST /v1/worktrees/:wid/wake`、`POST /v1/worktrees/:wid/handover`。
- **代码树、Git 审阅与行级批注**：
  - `GET /v1/worktrees/:worktree_id/tree`、`GET /v1/worktrees/:worktree_id/search`、`GET /v1/worktrees/:worktree_id/files/content`（及相对路径静态图片流读取）。
  - `GET /v1/worktrees/:wid/git/status`、`GET /v1/worktrees/:wid/git/diff`、`POST /v1/worktrees/:wid/git/hunks/{stage,unstage,discard}`。
  - `GET /v1/code-comments`、`POST /v1/code-comments`、`PATCH /v1/code-comments/:comment_id`、`DELETE /v1/code-comments/:comment_id`；`POST /v1/sessions/:sid/messages` 支持携带 `code_comment_ids` 在单事务内原子展开代码批注并更新为 `sent`。
- **真终端与端口探测**：
  - `GET /v1/worktrees/:wid/terminals`、`POST /v1/worktrees/:wid/terminals`、`POST /v1/terminals/:tid/resize`、`POST /v1/terminals/:tid/signal`、`DELETE /v1/terminals/:tid`。
  - `POST /v1/auth/stream-ticket`（固定申请 `channel: "terminal"`, `resource_id: tid`）→ `GET /v1/terminals/:tid/ws?ticket=<ticket>`（支持二进制/文本输入输出帧、`resize`、`replay_done`、`process` 状态帧、`ping`/`pong` 及设备吊销 `4401` / 越权 `4403` 即时断连）。
  - `GET /v1/worktrees/:wid/ports`（兼容真实 `worktree_id` 与 `botws_<bot_id>`）。

### 5.3 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 统一投递 `workbench.command` 事件（合法 `action` 枚举为 `open_tab` 配合 `tab_kind: "terminal" | "browser" | "file"`、`close_tab`、`focus_tab`、`toggle_split`、`cleanup_lease`），携带 `command_id`、`bot_id`、`session_id`、`lease_id`、`terminal_id`、`pane`、`focus` 与 `summary`；前端处理后回调 `POST /v1/workbench/ack` 记录送达回执。
  - `code_comment`、`project`、`worktree` 变更均经 Outbox 发射实体增量事件，驱动多窗口与分屏实时刷新。

### 5.4 `ello` CLI 契约

终端与工作树命令全部走统一 `/v1/` 控制面，默认输出单行紧凑确定性 JSON（支持 `--fields`、`--dry-run` 与 16 KiB 自动截断分页）：

```bash
# 1. 受管 PTY 终端完整生命周期（统一 /v1/workbench/*，无交互式 attach）
#    --wait-exit 时若子命令 exit_code != 0 或 command_ok == false，CLI 仍输出完整 JSON 并返回退出码 1
ello terminal run \
  --command 'go test -race ./biz/service/workspacert/...' \
  --name 'workspacert-test' \
  [--wait-exit | --ready-port <port> | --ready-http '<url>' | --ready-regex '<regex>'] \
  [--timeout 30] [--lease run|session|acceptance|manual] [--split right|current] [--idempotency-key <key>] [--dry-run]

ello terminal read <terminal_id> [--lines 80] [--cursor <line_offset>] [--fields <cols>]
ello terminal wait <terminal_id> [--for exit|port|http|regex] [--wait-exit | --ready-port <port> | --ready-http '<url>' | --ready-regex '<regex>'] [--timeout 30] [--lines 80]
ello terminal kill <terminal_id> [--grace <sec>] [--dry-run]
ello terminal list [--all] [--fields <cols>]
ello terminal cleanup (--id <tid> | --lease-id <lid> | --all-owned) [--dry-run]

# 2. 一键启动本地服务、就绪探活并铺设分屏验收现场（默认 acceptance 租约，支持 --no-open）
ello terminal stage \
  --command 'pnpm --filter @ello/app dev --port 5173' \
  --ready-http 'http://127.0.0.1:5173' \
  --url 'http://127.0.0.1:5173' \
  [--no-open] \
  --summary '前端分屏工作台热更新预览' \
  [--dry-run]

# 3. 隔离 Worktree 总览、详情、创建、移交与释放
#    未传 --project 时按「当前会话绑定项目 -> 当前工作目录命中 -> 唯一授权项目」自动定位，多候选返退出码 2
ello worktree ps [--all] [--project <id|name>] [--limit 50] [--fields <cols>]
ello worktree show <worktree_id> [--fields <cols>]
ello worktree list [--project <id|name>] [--fields <cols>]
ello worktree create --branch 'feat/workbench-lease' [--project <id|name>] [--base 'dev'] [--lease-mode exclusive|shared_readonly] [--idempotency-key <key>] [--dry-run]
ello worktree handover <worktree_id> --to <bot_name|id> [--instruction '请继续完成联调'] [--dry-run]
ello worktree release <worktree_id> [--delete] [--delete-branch] [--dry-run]
```

---

## 6. 关键设计取舍

1. **工具分屏按会话隔离（`SplitWorkbenchCanvas`），单会话时隐去多余标签头**：每条会话独立维护自己的代码、终端、内置浏览器、`/btw` 旁问与委派围观分屏，互不串台；仅与 Bot 纯聊天时保持干净的单幅对话纸面，需要看代码或跑服务时一键切出最多 4 格分屏，通过顶层 Portal 保活实现拖拽与跨路由切换零重建。
2. **`TerminalTab` 真实附着后端同一 `terminal_id` + `stage` 默认 `acceptance` 租约**：由 Go 后端集中托管 PTY 既规避了 Electron 打包 `node-pty` 的跨平台原生编译脆弱性，又让人类点开标签即可回放 `128 KiB` 启动日志并随时 `Ctrl+C` 接管 Agent 启动的服务；将 `stage` 默认租约设为 `acceptance`（关单或 2h 空闲回收）则消除了“Agent 本轮刚把预览页铺好、Run 一结束服务就被立刻杀掉”的体验断层。
3. **聚焦左侧目录树、Diff 批注审阅与 Markdown 富预览**：人类与 AI 协作时 90% 的代码动作是查看改动文件、审阅 Diff 并圈行写批注交回 Bot 修改；围绕 `@pierre/diffs` Hunk 操作、Markdown 富预览、本地 HTML 浏览器与原子展开的行级 `code_comments` 打磨核心审阅体验，保持工作台简洁聚焦。
