# 单会话分屏工作台、代码审阅与受管 PTY 终端

本文档说明 Ello 单会话分屏工作台（`SessionWorkbench`）、Git 工作树与 4 类虚拟文件根、结构化 Diff 行级批注，以及跨路由保活真 PTY 终端与 4 级进程树租约的端到端工程设计。关联底层实现细节见 [客户端架构](../frontend/client-architecture.md)、[实时流协议](../backend/realtime-streaming-protocols.md) 与 [CLI 与 Skills 架构](../backend/cli-ax-and-skills-architecture.md)。

---

## 1. 设计背景与边界

在多 Bot 并行编码场景下，工程师与 Agent 需要在同一上下文里高频完成四件事：阅读与修改代码、审阅 Git Diff 并给出精确到行的修改意见、拉起本地开发服务器验证运行效果、随时查看或接管终端输出。如果将对话窗口、代码编辑器与系统终端拆散在独立应用中，不仅每次核对改动都要手动切换目录和分支，Agent 后台拉起的开发服进程也极易在回合结束或异常退出后变成孤儿进程，长期霸占本地端口。同时，若后台会话中的 Agent 在打开文件或网页预览时直接强行切换前端路由或抢夺操作系统窗口焦点，会严重打断用户正在进行的输入。

围绕上述工程痛点，工作台子系统划定以下职责边界：

- **每会话独立严格二叉树分屏**：每个 `/s/:sessionId` 会话拥有独立的二叉树布局状态（最多 `4` 个分屏叶节点，单格最小 `320×200` 像素，主对话页签受保护永不可关闭），支持同屏并排放置对话、代码/Diff、真 PTY 终端、网页预览板、`/btw` 旁问、单流委派围观与系统提示词透视。
- **Git 工作树与 4 类受控文件根**：统一管理 `projects`、`worktrees` 与 `retired_worktree_names`，提供 5 维结构化 Git Diff（`working` / `staged` / `branch` / `commit` / `range`）、Hunk 级暂存/撤回、无损 `git stash create` 检查点以及行级审阅评论 `code_comments`；同时将文件树浏览与全文检索扩展到 `worktree`、`bot_workspace`、`item_artifacts`、`session_scratch` 4 类沙箱根目录。
- **跨路由保活真 PTY 终端与 4 级进程树租约**：前端维护跨路由 DOM 保活与 WebGL 显式回收池（支持 `xterm` 与 `ghostty-web` 双渲染后端）；服务端 `workspacert/workbench` 与 `pkg/proc` 对每个受管终端绑定 `run` / `session` / `acceptance` / `manual` 4 级生命周期租约，内置回环 TCP/HTTP/日志正则就绪探针，按生命周期自动整树回收子进程。
- **温和导航与后台静默铺场**：`ello open` 与 `ello terminal stage` 默认不抢夺前台会话与系统窗口焦点；目标会话不在当前视口时，仅在后台预置目标分屏布局，并通过顶栏下方的非打断通知条 `StageReadyBanner` 提示用户按需一键跳转。
- **明确不做的事**：不在应用内复刻重型 LSP 语义分析 IDE（聚焦 `os.OpenRoot` 安全读写、ripgrep 检索与 `@pierre/diffs` 审阅）；`ello` CLI 严禁提供阻塞式交互 `terminal attach`，所有 Agent 与脚本终端操作均通过结构化 JSON 子命令完成。

---

## 2. 端到端业务与技术主链路

### 2.1 前端分屏工作台组件与状态分层

| 模块路径 | 层级职责 | 关键工程约束 |
| :--- | :--- | :--- |
| `src/app/routes/Root.tsx` | 跨路由常驻挂载容器 | 在恒定 DOM 树层级挂载 `SessionWorkbench`；切换至总览或设置路由时仅施加 `w-0 h-0 inert` 隐藏而不卸载组件，保持 PTY 缓冲与编辑器滚动位置不丢失 |
| `src/store/workbench-layout.ts` | 纯函数二叉树布局引擎 | 严格二叉树 `LayoutNode`（叶节点 `group` + 内部节点 `split`），零 React/DOM 依赖；强制 `MAX_PANES = 4`、`MIN_PANE_WIDTH = 320`、`MIN_PANE_HEIGHT = 200` 与空组自动折叠 |
| `src/store/workbench-space-sync.ts` | 实体去重与本地持久化 | `200ms` 防抖写入 `localStorage['ello.workbench.spaces.v3']`；持久化前自动剔除 `home`/`draft`/`launcher` 瞬态页签，并通过 `getWorkbenchTabEntityKeys` 消除跨分屏重复打开同一实体 |
| `src/store/workbench.ts` | 工作台全局 Zustand Store | 维护每会话 `BotSpace`、分屏激活态、后台就绪通知队列及 `registerWorkbenchTabDisposer` 页签卸载资源回收钩子 |
| `features/code-review/` | 文件树、编辑器与 Diff 审阅 | `CodeBrowserPanel` 结合 `@pierre/diffs` `1.7.3` 渲染双栏/单栏 Diff，支持行号区间拖拽创建 `code_comments` 并一键批量发回当前会话 |
| `features/workspace-panel/` | 真 PTY 终端池与双渲染器 | `pty-pool.ts`（实例保活与 `50ms` 缩放防抖）、`pty-transport.ts`（二进制 WS 传输）、`pty-webgl.ts`（WebGL 上下文显式释放）、`terminal-renderer-adapter.ts`（`xterm` + `ghostty-web@0.4.0` 静默回退） |

### 2.2 自动铺场、温和导航与行级批注时序主链路

当 Agent 在会话中执行 `ello terminal stage` 一键拉起本地开发服并打开分屏预览，或人类在代码审阅面板批量提交行级修改意见时，前后端按以下时序协同：

```mermaid
sequenceDiagram
    participant Agent as "Agent / ello CLI"
    participant Server as "ello-server (workspacert)"
    participant Proc as "proc.LeaseManager & PTY"
    participant SSE as "Global / Session SSE"
    participant UI as "SessionWorkbench & Dispatcher"

    Agent->>Server: POST /v1/workbench/stage (cmd, wait_port, url, lease="acceptance")
    Server->>Proc: 创建或复用租约并拉起受管 PTY 进程组
    loop 每 100ms 回环探针直至就绪或超时
        Server->>Proc: 探测 127.0.0.1:port / HTTP 2xx-3xx / 日志正则
    end
    alt 探针超时或子进程提前异常退出
        Server->>Proc: 原子终止刚拉起的 PTY 进程树并释放租约
        Server-->>Agent: 返回错误与尾部脱敏日志 (CLI Exit 1/6)
    else 探针就绪
        Server->>SSE: 广播 workbench.command (打开终端与网页预览分屏)
        alt 用户当前正停留在目标会话 /s/:sid
            SSE-->>UI: 原地拆出右侧分屏并挂载 PTY WS 与预览页签
            UI->>Server: POST /v1/workbench/ack (status="applied")
        else 用户位于总览页或其他会话
            SSE-->>UI: 后台静默更新目标会话布局树，不切路由不抢焦点
            UI->>UI: 顶栏下方弹出 StageReadyBanner 供一键跳转
            UI->>Server: POST /v1/workbench/ack (status="staged_background")
        end
        Server-->>Agent: 200 OK (terminal_id, lease_id, ready=true, ack_status)
    end

    Note over UI,Server: 人类在右分屏审阅 Diff 并批量发送行级评论
    UI->>Server: POST /v1/code-comments (status="open", side="new", lines 42..48)
    UI->>Server: POST /v1/code-comments/batch-send (comment_ids, session_id)
    Server->>Server: WriteTx 原子更新 status="sent" + 写 change_events + 组装锚点消息入队会话
    Server->>SSE: Global SSE entity.changed + Session SSE run.state
```

全页启动器（在空分屏点击 `+` 打开 `launcher` 页签）与 CLI 温和导航命令 `ello open {file,url,session,item,diff,bot,terminal}` 共用同一套分发机制：`POST /v1/workbench/focus` 先检查 `ActiveGUISubscriberCount()`，若当前无桌面或 Web GUI 在线则直接返回 `ack_status = "no_gui_connected"`，绝不阻塞或私自拉起桌面进程；若有 GUI 在线则下发 `ui.navigate` 事件，且对一切 `agent_run` 调用方强制覆写 `focus = false`，从协议层根除后台 Agent 抢夺系统窗口焦点的可能。

---

## 3. 核心状态机与并发控制

### 3.1 受管进程树 4 级租约与行级评论状态机

工作台最核心的两个有状态实体是受管终端进程租约（`proc.LeaseLevel`）与行级代码审阅评论（`code_comments.status`）：

```mermaid
stateDiagram-v2
    state "受管进程树 4 级租约 (pkg/proc)" as LeaseSM {
        [*] --> Active : CreateOrReuse + 挂载 TreeGuard
        Active --> Reclaiming : run 结束 (level=run)
        Active --> Reclaiming : 会话归档或删除 (level=session)
        Active --> Reclaiming : 关联 WorkItem 完结或 2h TTL 到期 (level=acceptance)
        Active --> Reclaiming : 显式 cleanup / kill / 服务优雅停机 (level=manual)
        Reclaiming --> Released : POSIX 进程组 SIGTERM->3s->SIGKILL / Windows Job Object 终止
    }

    state "行级代码评论 (code_comments)" as CommentSM {
        [*] --> open : POST /v1/code-comments
        open --> sent : POST /v1/code-comments/batch-send (WriteTx 批量锁定)
        open --> resolved : PATCH /v1/code-comments/:id (expected_revision)
        sent --> resolved : PATCH /v1/code-comments/:id (Agent 修复后标记已解决)
    }
```

### 3.2 并发互斥、乐观锁与 GPU 资源保护机制

1. **二叉树分屏纯函数不变量与防原型链污染**：
   - `workbench-layout.ts` 所有树变换（拆屏、拖拽吸附 `left|right|top|bottom|center`、调整分割比 `ratio`、关页签）均为纯函数不可变更新；新节点 ID 基于当前树内最大序号确定性派生（`g-1`、`s-1`），无模块级可变全局变量；动态字典写入统一拦截 `__proto__`、`constructor`、`prototype` 并通过 `Object.defineProperty` 写入自有属性。
   - 当某分组最后一个非受保护页签被关闭时，该 `group` 自动折叠，父 `split` 直接退化为其兄弟子树，保证树中永不出现空分屏壳；拖拽分割线或新增分屏前预先按当前视口宽高试算所有叶节点矩形，任一叶节点小于 `320×200` 或总数超 `4` 格即拒绝落点（`DropRejectReason = 'min_size' | 'max_panes'`）。
2. **文件写入强 ETag 与元数据 `revision` CAS**：
   - `GET /v1/worktrees/{worktree_id}/files/content` 返回文件内容的强 `etag`；前端编辑器保存或 `PUT /v1/worktrees/{worktree_id}/files/content`、`DELETE /v1/worktrees/{worktree_id}/files` 必须携带 `expected_etag`，若期间 Agent 在磁盘上改写了同一文件导致 ETag 漂移，服务端立即拒绝并返回 `409 common.revision_conflict`。
   - `projects`、`worktrees`、`code_comments` 全部采用单调递增 `revision` 乐观锁；`POST /v1/code-comments/batch-send` 在单个 SQLite `WriteTx`（`BEGIN IMMEDIATE`）内仅将仍处于 `open` 态的评论批量流转为 `sent`，并发重复提交的评论自动归入 `skipped_ids`，防止同一批审阅意见向会话重复发送两遍。
3. **跨平台进程树强回收与 WebGL 显式防泄漏**：
   - 每个受管终端均运行在独立 `pkg/proc.TreeGuard` 下：Unix 使用独立进程组（`Setpgid`）向 `-pgid` 发送信号，Windows 绑定独立 Job Object 句柄；租约触发回收时先发温和终止信号，超默认 `3s` 宽限期仍存活则升级强杀，并清空关联端口缓存。
   - 浏览器对单页面活跃 WebGL 上下文数量有硬上限（通常 8–16 个）。`pty-webgl.ts` 在终端页签被 `registerWorkbenchTabDisposer` 销毁或触发 `onContextLoss` 时，显式调用 `WEBGL_lose_context.loseContext()` 并将底层 `<canvas>` 宽高归零，立即交还 GPU 槽位；若用户开启 `ghostty-web@0.4.0` 实验开关，则走 Canvas2D + WASM 路径（零 WebGL 槽位占用），WASM 加载失败时在适配器内静默降级回 `xterm`，保证零 `console.error`、零白屏。

---

## 4. 数据库结构与存储不变量

### 4.1 工作区与代码审阅域 ER 图（对齐 `00001_init.sql`）

> 受管 PTY 终端会话与 4 级进程租约属于绑定操作系统 PID/PGID 的进程期瞬态资源，驻留 `ello-server` 内存（服务重启后旧 PID 自然失效）；持久化工作区、工作树租约与行级代码评论存储于以下 6 张 SQLite 表：

```mermaid
erDiagram
    projects ||--o{ bot_projects : "project_id CASCADE"
    projects ||--o{ worktrees : "project_id CASCADE"
    projects ||--o{ retired_worktree_names : "project_id CASCADE"
    projects ||--o{ code_comments : "project_id CASCADE"
    worktrees ||--o{ worktrees : "parent_worktree_id SET NULL"
    worktrees ||--o{ worktree_leases : "worktree_id CASCADE"
    worktrees ||--o{ code_comments : "worktree_id CASCADE"
    sessions ||--o{ code_comments : "session_id CASCADE"

    projects {
        TEXT id PK "proj_*"
        TEXT name
        TEXT root_path
        TEXT host_id "默认 local"
        INTEGER is_git_repo
        TEXT nested_repos_json
        TEXT default_branch
        TEXT default_bot_id FK
        TEXT archived_at
        INTEGER revision
    }

    bot_projects {
        TEXT bot_id PK,FK
        TEXT project_id PK,FK
        TEXT access_role "member | readonly"
        TEXT created_at
    }

    worktrees {
        TEXT id PK "wt_*"
        TEXT project_id FK
        TEXT repo_rel_path
        TEXT path
        TEXT branch
        TEXT base_branch
        INTEGER is_primary
        TEXT owner_bot_id FK
        TEXT parent_worktree_id FK
        TEXT kanban_status "todo | in_progress | in_review | done"
        TEXT sleep_state "active | sleeping"
        INTEGER revision
    }

    retired_worktree_names {
        TEXT project_id PK,FK
        TEXT dir_basename PK
        TEXT retired_at
    }

    worktree_leases {
        TEXT worktree_id PK,FK
        TEXT holder_key PK
        TEXT holder_dispatch_id FK
        TEXT holder_session_id FK
        TEXT mode "exclusive | shared_readonly"
        TEXT acquired_at
        TEXT expires_at
    }

    code_comments {
        TEXT id PK "cmt_*"
        TEXT session_id FK
        TEXT project_id FK
        TEXT worktree_id FK
        TEXT file_path
        TEXT commit_sha
        INTEGER start_line
        INTEGER end_line
        TEXT side "file | new | old"
        TEXT body
        TEXT status "open | sent | resolved"
        INTEGER revision
    }
```

### 4.2 4 类显式文件作用域根（File-Scope Roots）与存储不变量

`workspacert/files/scope_root.go` 将工作台文件树、全文搜索与只读预览统一抽象为 4 类显式作用域根：

| 根类型 (`Root Kind`) | 路由虚拟 `worktree_id` | 物理磁盘路径 | 公开文件 API 权限 | 用途说明 |
| :--- | :--- | :--- | :--- | :--- |
| `worktree` | `<wid>`（`wt_*`） | 注册的本地项目或 Git Worktree 目录 | **读写**（强 ETag 保护） | 日常源码浏览、编辑、ripgrep 搜索与 Git 操作 |
| `bot_workspace` | `botws_<bot_id>` | `$ELLO_HOME/bots/<bot_id>/workspace` | **只读虚拟根** | 浏览免 Git 任务的 Bot 专属工作区产出物 |
| `item_artifacts` | `item_<item_id>` | `$ELLO_HOME/items/<item_id>/artifacts` | **只读虚拟根** | 在分屏工作台直接预览跨 Bot 工作项共享交付产物 |
| `session_scratch` | `scratch_<sid>` | `$ELLO_HOME/sessions/<sid>/scratch` | **只读虚拟根** | 预览当前会话生成的临时脚本、图表与 HTML 可视化产物 |

核心领域存储不变量：

1. **活跃根路径与主工作树局部唯一**：`uq_projects_active_root_path` 保证未归档项目的 `root_path` 全局唯一；`uq_worktrees_primary_per_repo` 保证每个 `(project_id, repo_rel_path)` 最多只有 1 个 `is_primary = 1` 的主工作树（主工作树禁止通过 `DELETE /v1/worktrees/:wid` 删除）。
2. **退役工作树目录名永不复用（`retired_worktree_names`）**：子 Worktree 被删除后，其目录基名写入 `retired_worktree_names (project_id, dir_basename)`；后续新建子工作树自动避开已退役名称，防止残留终端句柄、编辑器缓存或延迟异步日志误写入同名新目录。
3. **`safefs` 与 `os.OpenRoot` 全路径沙箱隔离**：所有 4 类文件根均通过 Go 1.25 `os.OpenRoot` 打开，配合 `pkg/safefs` 逐级拦截 `..` 穿越、POSIX 符号链接、Windows NTFS Directory Junction（重解析点）、扩展路径前缀（`\\?\`）、驱动器相对路径（`C:foo`）、NTFS 备用数据流（`::$DATA`）、尾随点/空格以及保留设备名（`CON`/`NUL`/`COM1` 等），并硬阻断访问 `.ssh`、`.gnupg`、`.aws`、`.kube` 与 `$ELLO_HOME` 控制面密钥文件。
4. **破坏性 Git 丢弃强制前置备份**：调用 `/v1/worktrees/{wid}/git/discard` 或 `/v1/worktrees/{wid}/git/hunks/discard` 丢弃工作区改动前，服务端强制先执行无侵入 `git stash create` 生成悬空提交对象并返回 `backup_checkpoint_ref`，确保任何误删改动均可通过 `/v1/worktrees/{wid}/git/restore` 完整找回。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 `/v1/` HTTP 路由契约

| 路由分组与代表端点 | 允许角色 | 所需 Scope | 核心语义与约束 |
| :--- | :--- | :--- | :--- |
| `GET /v1/fs/dirs`<br>`POST /v1/projects` · `POST /v1/projects/{clone,init}` | `local_admin`, `ui_client` | `api:read` / `api:write` | 浏览宿主机允许目录，注册、异步克隆（`202`）或初始化 Git 项目 |
| `GET /v1/projects`<br>`GET /v1/projects/{pid}/worktrees` · `GET /v1/worktrees/ps` | `local_admin`, `ui_client`, `agent_run` | `projects:read` / `worktrees:read` | `agent_run` 按三层项目可见性过滤；`/v1/worktrees/ps` 纯查 SQLite 与内存端口缓存，零磁盘/Git 扫描 |
| `POST /v1/projects/{pid}/worktrees`<br>`POST /v1/worktrees/{wid}/{release,handover}` | `local_admin`, `ui_client`, `agent_run` | `worktrees:write` | 创建单仓或嵌套多仓协调 Worktree（`agent_run` 默认原子获取租约）、释放租约或跨 Bot 移交所有权 |
| `GET /v1/worktrees/{wid}/git/{status,diff}`<br>`POST /v1/worktrees/{wid}/git/{stage,unstage,commit,merge,push,checkpoints,restore,discard}`<br>`POST /v1/worktrees/{wid}/git/hunks/{stage,unstage,discard}` | `local_admin`, `ui_client` | `api:read` / `api:write` | `diff` 支持 5 种 `scope` 与 `exclude_tests`；`commit`/`merge` 支持自动剥离 AI `Co-Authored-By` 署名行 |
| `GET /v1/worktrees/{worktree_id}/{tree,search,files/content}`<br>`PUT /v1/worktrees/{worktree_id}/files/content`<br>`POST /v1/worktrees/{worktree_id}/files` · `POST /v1/worktrees/{worktree_id}/files/rename`<br>`DELETE /v1/worktrees/{worktree_id}/files` | `local_admin`, `ui_client` | `api:read` / `api:write` | 支持 4 类 `worktree_id`（其中 3 类虚拟根拒绝写请求返 `403`）；写操作强制 `expected_etag` |
| `GET\|POST /v1/code-comments`<br>`PATCH\|DELETE /v1/code-comments/{comment_id}`<br>`POST /v1/code-comments/batch-send` | `local_admin`, `ui_client` | `api:read` / `api:write` | 行级审阅评论 CRUD 与原子批量发回会话 |
| `GET\|POST /v1/worktrees/{wid}/terminals`<br>`POST /v1/terminals/{tid}/{resize,signal}` · `DELETE /v1/terminals/{tid}`<br>`GET /v1/worktrees/{wid}/ports` | `local_admin`, `ui_client` | `api:read` / `api:write` | GUI 交互终端生命周期管理与工作树活跃监听 TCP 端口扫描 |
| `GET /v1/workbench/list` · `GET /v1/workbench/terminals/read`<br>`POST /v1/workbench/terminals/{run,wait,kill}`<br>`POST /v1/workbench/{browser/open,file/open,stage,cleanup}` | `local_admin`, `ui_client`, `agent_run` | `workbench:read` / `workbench:write` | 受管租约终端执行、就绪等待、自动铺场与租约清理；`agent_run` 严格锁定在自身 Bot 与 Session 作用域 |
| `POST /v1/workbench/focus`<br>`POST /v1/workbench/ack` | `focus`: 含 `agent_run`<br>`ack`: 仅管理端/GUI | `workbench:focus`<br>`api:write` | 请求桌面 UI 温和导航（默认等待 `1500ms` GUI 回执）；前端应用布局后回调 `ack` |

### 5.2 实时流与 PTY WebSocket 协议

- **Global SSE（`GET /v1/events/stream`）**：广播 `workbench.command`（驱动跨会话后台铺场与 `StageReadyBanner`）、`ui.navigate`（驱动 `ello open` 温和跳转）以及 `worktree`/`code_comment` 的 `entity.changed` 增量帧。
- **Per-Session SSE（`GET /v1/sessions/{sid}/stream`）**：向当前打开的会话实时推送 `workbench.command`，实现毫秒级同屏拆窗。
- **终端 PTY WebSocket（`GET /v1/terminals/:tid/ws`）**：通过 `POST /v1/auth/stream-ticket?channel=terminal` 换取 `30s` 单次票据建连：
  - **二进制帧（`BinaryMessage`）**：双向传输原始 PTY UTF-8/ANSI 字节流；连接建立后服务端先重放环形历史缓冲，随即发送文本帧 `{"type":"replay_done","terminal_id":"...","cols":120,"rows":36,"status":"running"}`。
  - **JSON 文本控制帧**：客户端上行 `input`、`resize`、`signal`、`ping`；服务端下行 `replay_done`、`process`（前台活跃子进程变化）、`exit`（含退出码）、`pong`、`error`。
  - **专用关闭码**：`4401`（设备凭据被吊销或未授权）、`4403`（角色越权，如 `execution_node` 禁连 PTY）、`4404`（终端不存在或已销毁）。

### 5.3 `ello` CLI 工作台命令契约

| CLI 命令 | 典型参数与行为 | 语义退出码 |
| :--- | :--- | :--- |
| `ello open file <path>[:line]`<br>`ello open diff [path[:line]]`<br>`ello open url <url\|local.html>`<br>`ello open {session,item,bot,terminal} <id>` | 统一调用 `POST /v1/workbench/focus`；支持 Windows 盘符路径解析（如 `C:/dir/a.go:42`）；无 GUI 连接时返回 `ack_status="no_gui_connected"` 且不报错 | `0` 成功；`2` 路径/参数校验失败；`3` 鉴权拒绝 |
| `ello terminal run --command '<cmd>'` | 支持 `--wait-exit` 或 `--ready-port` / `--ready-http` / `--ready-regex`（互斥）、`--lease run\|session\|acceptance\|manual`、`--reuse`、`--timeout 0.5..300` | `0` 就绪或零退出；**`1` 子进程非零退出**；`2` 参数冲突 |
| `ello terminal read <terminal_id>` | 返回经 `SecretRedactor` 脱敏的尾部输出（`--lines 1..2000`，默认 `80`）与监听端口；支持 `--cursor <line_offset>` 向历史旧行倒序翻页 | `0` 成功；`4` 终端不存在 |
| `ello terminal wait <terminal_id>` | 阻塞等待既有受管终端满足端口、HTTP、正则或退出条件 | `0` 命中条件；`1` 子进程失败；`6` 等待超时 |
| `ello terminal stage --command '<cmd>' --url '<url>'` | 原子执行「拉起开发服 → 等就绪探针 → 打开分屏网页预览」，默认绑定 `acceptance` 租约；探针失败自动杀进程回滚 | `0` 铺场就绪；`1` 启动失败已回滚；`6` 探针超时已回滚 |
| `ello terminal {list,kill,cleanup}` | `list` 查看活跃租约与终端；`kill` 终止单个终端进程组；`cleanup` 按 `--lease-id` 或 `--all-owned` 批量回收租约并释放端口 | `0` 成功；`3` 跨作用域越权；`4` 目标不存在 |
| `ello worktree {ps,list,show,create,release,handover}` | 查看活跃工作树进程/租约/端口概览、创建隔离工作树、释放租约（可选顺带清理干净非主工作树）或跨 Bot 移交工作树 | `0` 成功；`2` Git 错误；`5` 独占租约冲突 |

---

## 6. 关键工程取舍

1. **纯函数严格二叉树分屏 vs 自由浮动多窗口 / 任意网格面板**
   - **取舍**：放弃像传统桌面 IDE 那样允许无限拆格或脱离主窗口自由悬浮的复杂停靠系统，限定为单会话内最多 `4` 格（最小 `320×200`）的严格二叉树 `group | split`。
   - **收益与代价**：牺牲了超宽屏下同时平铺 5 个以上工具面板的自由度，但换来了窄窗口下绝不出现挤压变形的死角面板、O(1) 可预测的拖拽碰撞预判、空组自动无痕折叠，以及仅用百字节 JSON 即可在 `localStorage` 中无损持久化和跨会话秒级恢复。
2. **服务端受管 PTY + 4 级进程租约 vs 无状态后台 Shell 子进程**
   - **取舍**：Agent 启动长驻开发服或构建监控时，不走一次性脱离管控的 `nohup / &` 后台命令，而是强制纳入服务端 PTY 管理器并绑定 `run / session / acceptance / manual` 租约与回环就绪探针。
   - **收益与代价**：服务端需额外维护环形输出缓冲、进程组/`JobObject` 句柄与端口扫描缓存，但彻底根治了多 Agent 并发测试后遗留满屏僵尸 Node/Go 进程与端口冲突的顽疾，且人类随时可在前端点开同一个 `terminal_id` 实时观察彩色日志或直接按键介入。
3. **WebGL 显式 `loseContext` + Ghostty WASM 双后端 vs 全量常驻 WebGL 实例**
   - **取舍**：不为所有后台隐藏页签长期占着活跃 `@xterm/addon-webgl` 上下文，而是在页签销毁或上下文丢失时主动调用 `WEBGL_lose_context.loseContext()` 释放 GPU 槽位，并提供零 WebGL 占用的 `ghostty-web@0.4.0`（Canvas2D + WASM）可选渲染通道。
   - **收益与代价**：多了一层 `terminal-renderer-adapter.ts` 抽象与上下文重建逻辑，但彻底消除了重度使用多个分屏终端后触发 Chromium WebGL 上下文耗尽、导致整窗黑屏或字体花屏的稳定性隐患。
4. **后台静默铺场 + `StageReadyBanner` vs 命令直接强切前端路由与焦点**
   - **取舍**：当后台 Bot 调用 `ello terminal stage` 或 `ello open` 时，若用户不在该会话中，拒绝直接跳转路由或调用 Electron `window.focus()`，改为后台写好布局树并弹出顶部轻量横幅。
   - **收益与代价**：后台 Agent 无法强迫用户立刻看到它打开的页面，但守住了多 Bot 并行时最重要的交互底线——用户正在打字或审阅的当前屏幕永远不会被其他后台任务突然切走。
