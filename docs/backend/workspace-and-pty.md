# 工作区、Git Diff/批注与真 PTY 终端

> **Agent 速查卡**
> - **源码入口**：`server/biz/service/workspace/`（`projects.go`、`worktrees*.go`、`git_*.go`、`prs*.go`、`dirs*.go`、`paths*.go`）、`server/biz/service/workspacert/`（`file_*.go`、`search_*.go`、`comments_*.go`、`terminal_*.go`、`ports_*.go`、`workbench_*.go`、`watcher_bridge.go`）、`server/pkg/pty/`、`server/pkg/watcher/`、`server/pkg/proc/`
> - **关键数据表 / API**：`projects`、`worktrees`、`retired_worktree_names`、`code_comments`；公开 HTTP 接口见 `docs/openapi.json`；实时终端流为 **`WS /v1/terminals/:tid/ws`**
> - **不可违反的边界**：所有文件读写统一经路径沙箱（结合 Go 1.25 `os.Root` 与跨平台 Reparse Point / NTFS Junction 守卫）防止目录逃逸；写文件强校验 `expected_etag`（冲突报 `409 ETAG_CONFLICT`）；PTY 子进程必须清洗父进程敏感环境变量并按进程组 / Windows Job Object 回收；Worktree 休眠时联动停 PTY 与退订 `pkg/watcher`
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/service/workspace/... ./biz/service/workspacert/... ./pkg/pty/... ./pkg/watcher/...`

---

## 1. Project、Worktree 生命周期与休眠联动

当多个 Bot 同时在多个 Git Worktree 中并行开发时，若不管理休眠状态，挂在每个 Worktree 下的终端进程、本地开发服务器和文件监听器会持续占用端口、句柄与 CPU。

控制面将仓库拆为两层实体：
- **`projects`（`proj_<ULID>`）**：逻辑仓库入口，记录主目录、默认分支与 `bot_projects` 授权关系；支持发现已有仓库、初始化新仓库或从受控白名单 URL 克隆（`dirs_clone_url.go` 校验协议与防 SSRF/参数注入）。
- **`worktrees`（`wt_<ULID>`）**：基于真实 `git worktree` 的隔离工作目录，维护看板状态（`todo | in_progress | in_review | done`）、休眠态（`active | sleeping`）与归属 `owner_bot_id`；删除后的名称记入 `retired_worktree_names` 避免历史引用歧义。

### 休眠联动清理流程

当 Worktree 从 `active` 切换为 `sleeping`：
1. 立即通过 `TerminalService` / `pkg/pty` 终止该 Worktree 下所有活跃 PTY 终端及子进程树；
2. 退订 `pkg/watcher` 对该目录的引用计数监听，释放操作系统 `inotify` / `FSEvents` / `ReadDirectoryChangesW` 句柄；
3. 持久化 `sleep_state = 'sleeping'` 并经 `change_events` 广播增量事件，前端同步更新状态。

```mermaid
flowchart TD
    Active["Worktree: active"] -->|"触发休眠"| Check{"当前是否为 active?"}
    Check -->|"已是 sleeping"| Noop["幂等返回"]
    Check -->|"是"| StopPty["终止该 Worktree 全部 PTY 及其进程组 / Job Object"]
    StopPty --> Unwatch["退订 pkg/watcher 目录监听"]
    Unwatch --> Persist["WriteTx 更新 sleep_state = 'sleeping' + Outbox 广播"]
    Persist --> Sleeping["Worktree: sleeping (零后台占用)"]
    Sleeping -->|"重新打开 / 恢复会话"| Wake["切回 active -> 按需重建监听与终端"]
```

---

## 2. 路径沙箱、强 ETag 并发锁与高速代码检索

### 2.1 跨平台文件沙箱与读写保护（`workspacert/path_sandbox.go`、`file_*.go`）

- **全平台防逃逸校验**：文件树浏览、读取、写入、重命名与删除统一经过路径规范化与沙箱验证（结合 Go 1.25 `os.Root`）：
  - 剥离并规范化 Windows 扩展前缀（`\\?\`、`\\.\`、`\\?\UNC\`）；
  - 拒绝 Windows 驱动器相对路径（如 `C:foo`）、根相对路径（如 `/sub`）、NTFS 备用数据流（`:stream` / `::$DATA`）、尾部点/空格（如 `key.pem.`）以及 Windows 保留设备名（`CON`、`PRN`、`AUX`、`NUL`、`COM1-9`、`LPT1-9`）；
  - 通过 `os.Lstat` 与平台特定 Reparse Point 检测阻止符号链接与 NTFS Directory Junction 越界逃逸。
- **二进制嗅探（`file_detect.go`）**：读取前采样头部字节检测 NUL 字节与非文本控制字符比例，二进制文件不按 UTF-8 文本返回，避免损坏编辑器或模型上下文。
- **强 ETag 乐观锁（`file_rw.go` / `file_mutate.go`）**：按规范路径加锁并在写入前校验 `expected_etag`（内容哈希）；若磁盘文件已被 Bot 或外部编辑器修改，立即拒绝覆盖并返回 **`409 ETAG_CONFLICT`**（携带当前 ETag 供前端提示合并）。

### 2.2 高速全文搜索（`search_service.go`、`search_rg.go`、`search_go.go`）

- 优先调用 `ripgrep`（`rg`）子进程执行正则与字面量全文检索，默认尊重 `.gitignore`、跳过二进制文件，并对单次返回匹配数、单行长度和超时时间设置硬上限；
- 当宿主环境未安装 `rg` 时自动降级到纯 Go 检索实现（`search_go.go`），保证全平台功能可用。

---

## 3. Git Diff、Hunk 校验与行级代码批注（`code_comments`）

- **结构化 Diff 与 Hunk 锚定（`workspace/git_diff*.go`、`git_hunks.go`、`git_patch_validate.go`）**：控制面解析 `git diff` 为结构化 Hunk 并校验上下文指纹；对单 Hunk 执行暂存/撤销前先验证补丁与当前工作区一致，发生漂移立即拒绝并返回 **`409 DIFF_STALE`**，避免把补丁打错位置。
- **PR 视图与推送检查点（`prs.go`、`git_push_checkpoint.go`）**：支持拉取关联 PR 状态、审查意见并在推送前执行安全检查。
- **行级代码批注（`workspacert/comments_service.go`、`comments_batch.go`）**：存储在 `code_comments`（主键 `cmt_<ULID>`），支持标注在 `file`、`new`（Diff 新增侧）或 `old`（Diff 删除侧），状态沿 `open`（草稿）→ `sent`（打包发送给 Bot 处理）→ `resolved`（已解决）流转。

---

## 4. 真 PTY 终端、凭据过滤与跨平台进程回收

Ello 的全部工作区终端均由控制面后端 **`server/pkg/pty/`**（基于 `aymanbagabas/go-pty`）与 **`server/biz/service/workspacert/terminal_*.go`** 托管真实伪终端（Unix PTY / Windows ConPTY），前端仅通过 WebSocket 渲染 `@xterm/xterm` + `@xterm/addon-webgl`，不在 Electron 进程中另起第二套 PTY。

### 核心防线

1. **环境变量凭据过滤（`terminal_env.go`）**：启动 Shell 前清洗父进程环境，精确剥离 `ELLO_API_TOKEN`、`ELLO_RUN_TOKEN`、`ELLO_INTERNAL_URL`、连接器密钥、模型密钥及其他含 `TOKEN`/`SECRET`/`KEY`/`PASSWORD` 敏感键，杜绝用户在终端里执行 `env` 泄露控制面凭据。
2. **跨平台进程树回收（`server/pkg/proc/`、`terminal_proc_unix.go`、`terminal_proc_windows.go`）**：
   - POSIX 平台以独立进程组（PGID）启动，关闭时向整组投递 `SIGTERM` → 超时升级 `SIGKILL`（发送终止信号时不持有写背压锁，防止死锁）；
   - Windows 平台通过 Win32 Job Object 绑定整个进程树并在关闭时统一回收（重复挂载释放旧句柄前先清理 `LimitFlags`，避免误杀仍在运行的合法进程）。
3. **双向 WebSocket 协议（`server/biz/handler/realtime/pty_ws.go`、`pty_frames.go`）**：
   - 端点：`WS /v1/terminals/:tid/ws`，建连走一次性 `stream-ticket` 或 Bearer Token 校验（失败关 `4401`，终端不存在关 `4404`）；
   - 建连后先从环形缓冲（`pkg/pty/ringbuf.go`）重放历史输出二进制帧，再进入实时双向转发；
   - **服务端 → 客户端**：原始二进制帧（stdout/stderr），以及 JSON 控制帧 `{"type": "exit", "code": <int|null>}`、`{"type": "error", "code": "...", "message": "..."}`；
   - **客户端 → 服务端**：普通文本直接写入 PTY stdin，或发送结构化 JSON 控制帧：
     - `{"type": "resize", "cols": 120, "rows": 36}`
     - `{"type": "signal", "signal": "SIGINT"}`
     - `{"type": "input", "data": "go test ./...\n"}`

```mermaid
sequenceDiagram
    participant UI as "前端 xterm.js (WebGL)"
    participant WS as "realtime/pty_ws.go (WS /v1/terminals/:tid/ws)"
    participant Term as "TerminalService & pkg/pty"
    participant Proc as "独立进程组 / Windows Job Object"

    UI->>WS: "WebSocket 建连 (stream-ticket / Bearer)"
    WS->>Term: "校验终端存在并订阅输出流"
    Term-->>WS: "重放 pkg/pty/ringbuf 历史输出 (binary)"
    WS-->>UI: "恢复终端历史画面"

    UI->>WS: "输入文本 或 JSON {type: 'resize'|'signal'|'input'}"
    WS->>Term: "Write / Resize / Signal"
    Term->>Proc: "写入 PTY / 调整窗口 / 投递信号"
    Proc-->>Term: "stdout / stderr 字节流"
    Term-->>WS: "binary 帧推送"
    WS-->>UI: "实时渲染"

    Note over Term,Proc: 关闭终端 / Worktree 休眠 / 服务停机
    Term->>Proc: "POSIX killpg 或 Windows Job Object 整树回收"
    Term-->>WS: "JSON {type: 'exit', code: ...}"
```

---

## 5. 端口扫描、文件监听与工作台联动

- **端口发现（`workspacert/ports_service.go`、`ports_platform_{unix,windows}.go`）**：结合当前 Worktree 关联的终端进程树，扫描本机监听端口并缓存结果，在右侧工作台自动展示可一键预览的本地开发服务地址。
- **引用计数文件监听（`server/pkg/watcher/`、`workspacert/watcher_bridge.go`）**：
  - 跨平台基于 `fsnotify`（macOS 提供原生后端适配），按目录引用计数复用监听句柄，内置防抖合并（`debounce.go`）并忽略 `.git` 内部高频临时文件；
  - 内置 `path_guard.go` 与平台 `reparse_{unix,windows}.go`，拒绝跟随指向工作区外的符号链接或 NTFS Junction；
  - 变更批次通过 `watcher_bridge.go` 推入全局事件总线驱动前端文件树/Git 状态自动刷新，同时支持 Bot 记忆文件热重载。
- **工作台控制（`workspacert/workbench_*.go`）**：支持从控制面或 Agent 命令（`ello space file|terminal|browser`）安全打开指定文件、终端或预览标签，并通过 `SessionEventBusBridge` 下发 `workbench.command` 事件驱动前端精准切屏。
