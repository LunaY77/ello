# 工作区、Git Diff/批注与真 PTY 终端

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/workspace/`（`files.py`、`file_io.py`、`file_detect.py`、`search.py`、`watcher.py`、`comments.py`、`ports.py`、`git/`、`pty/`）与 `api/v1/{projects,worktrees,fs,workspace_files,comments,terminals,terminals_ws}.py`
> - **关键数据表 / API**：`projects`、`worktrees`、`code_comments`；HTTP 接口见 `docs/openapi.json`（`/v1/projects/*`、`/v1/worktrees/*`、`/v1/fs/*`、`/v1/terminals/*`）；双向终端流为 **`WS /v1/terminals/{tid}/ws`**（由后端 Python 托管真实 PTY）
> - **不可违反的边界**：所有文件操作必须经 `resolve_contained_path()` 校验真实路径防止符号链接逃逸；写文件强校验 `expected_etag`（冲突报 `409 ETAG_CONFLICT`）；PTY 子进程必须经 `CredentialFilter` 剥离服务端/连接器密钥并按进程组回收；Worktree 休眠时必须联动停 PTY 与退订 `FsWatcher`
> - **核心验证命令**：`cd python && uv run pytest tests/unit/services/workspace/ -q`

---

## 1. Project 与 Worktree 生命周期及休眠联动

**防什么事故**：开发者同时打开十几个 Git Worktree 跑不同的 Bot 任务时，如果不统一管理休眠，每个 Worktree 挂着的 PTY 终端、Dev Server 子进程和文件系统监听器会持续吃光文件描述符（FD）和 CPU。

`ello` 把代码仓库拆成两层持久实体（`ello/models/workspace.py`）：
- **`projects`（`proj_<ULID>`）**：逻辑仓库入口，记录主目录路径、默认分支与 `bot_projects` 授权关系。
- **`worktrees`（`wt_<ULID>`）**：基于真实 `git worktree` 的隔离工作目录，维护看板状态（`kanban_status: todo | in_progress | in_review | done`）、休眠状态（`sleep_state: active | sleeping`）与归属 `owner_bot_id`。

### `_on_worktree_sleep` 联动清理

在 `AppRuntime`（`ello/core/runtime.py`）装配 `GitService` 时，注入了 `on_worktree_sleep` 异步回调。当 Worktree 从 `active` 切到 `sleeping`（`services/workspace/git/worktree.py`）：
1. 立即调用 `PtyManager` 优雅停止该 Worktree 下全部运行中的 PTY 终端及其子进程组（防止孤儿 Dev Server 占用端口）；
2. 退订 `FsWatcher` 对该 Worktree 目录的监听句柄，释放操作系统 inotify/FSEvents 资源；
3. 失效 `PortScanner` 中该 Worktree 的端口缓存，避免界面继续显示已关闭的幽灵端口。

```mermaid
flowchart TD
    Active["Worktree 状态: active"] -->|"用户/调度触发休眠"| Check{"当前是否为 active?"}
    Check -->|"已是 sleeping"| Noop["幂等返回"]
    Check -->|"是"| Hook["触发 _on_worktree_sleep(worktree_id)"]
    Hook --> StopPty["PtyManager 停止该 Worktree 全部 PTY 进程组"]
    Hook --> Unwatch["FsWatcher 释放该目录监听句柄"]
    Hook --> InvalPort["PortScanner 失效对应端口缓存"]
    StopPty --> Persist["写 worktrees.sleep_state = 'sleeping' + 广播 SSE"]
    Unwatch --> Persist
    InvalPort --> Persist
    Persist --> Sleeping["Worktree 状态: sleeping (零后台资源占用)"]
    Sleeping -->|"用户重新打开 / 会话恢复"| Wake["切回 active -> 按需重建 FsWatcher 与 PTY"]
```

---

## 2. 文件读写边界、强 ETag 并发锁与 ripgrep 搜索

**防什么事故**：前端编辑器与后台 Bot 同时修改同一个文件时，直接覆盖写会静默吃掉另一方的改动；而直接把用户传来的相对路径拼到 `worktree_root` 上，遇到 `../../.ssh/id_rsa` 或指向外部的符号链接就会造成越权读/写。

### 路径边界与二进制保护（`files.py`、`file_io.py`、`file_detect.py`）

- **防逃逸路径解析**：所有树扫描、读取、写入、重命名与删除统一经 `resolve_contained_path()` 解析真实路径并验证 `is_within_root()`，越界直接抛 `InvalidWorkspacePathError`；目录删除受 `MAX_DELETE_NODES` 上限保护，防止误删整棵树。
- **二进制嗅探（`file_detect.py`）**：读取前采样前 `8192` 字节（`BINARY_SNIFF_BYTES`），检测 NUL 字节及非允许控制字符比例（阈值 `0.30`），二进制文件拒绝按 UTF-8 文本返回，避免把乱码塞进前端编辑器或模型上下文。
- **按路径锁 + 强 ETag 乐观锁**：`FileService` 维护按规范路径分片的 `WeakValueDictionary[str, asyncio.Lock]`；写入文件时强制校验 `expected_etag`（基于内容哈希计算），一旦磁盘内容已被 Bot 或外部编辑器改过，立刻拒绝写入并返回 **`409 ETAG_CONFLICT`**（携带 `expected_etag` 与 `current_etag` 供前端提示刷新合并）。
- **`.gitignore` 过滤与树懒加载**：`FileServiceConfig` 默认限制单文件大小、树深度与单次返回节点上限，并结合 `gitignore.py`（带超时保护）过滤构建产物目录。

### 高速代码检索（`search.py`）

`SearchService` 优先调用 `ripgrep`（`rg`）子进程执行正则/字面量全文检索，默认尊重 `.gitignore`、跳过二进制文件，并对单次匹配数、单行截断长度与超时时间设硬上限，避免在超大仓库里拖垮控制面事件循环。

---

## 3. Git Diff / Hunk 锚定与行级代码批注（`code_comments`）

**防什么事故**：用户在 Code Review 面板第 42 行留了批注，或者点击“仅暂存当前 Hunk”，结果后台 Bot 刚好改了同一个文件——如果不校验 Diff 快照版本，Patch 会打偏甚至把代码改坏。

- **结构化 Diff 与 Hunk 校验（`git/diff.py`、`git/diff_parser.py`、`git/hunks.py`）**：控制面把 `git diff` 解析为结构化 Hunk 列表并计算上下文指纹；执行单 Hunk 暂存/撤销或锚定写入时，若工作区内容已偏离原 Diff，立即拒绝并返回 **`409 DIFF_STALE`**，要求调用方先刷新最新 Diff。
- **行级代码批注（`comments.py`、`code_comments` 表）**：
  - 主键 `cmt_<ULID>`，关联 `session_id`、`worktree_id`、文件路径与行号范围；
  - `side` 枚举：`file`（直接浏览文件）、`new`（Diff 新增侧）、`old`（Diff 删除侧）；
  - `status` 生命周期：`open`（草稿未发）→ `sent`（已打包发给 Bot 修改）→ `resolved`（已解决）。

---

## 4. 真 PTY 终端、凭据过滤与进程组回收

**防什么事故**：
1. 终端子进程默认继承父进程环境变量——如果直接 `fork` 控制面进程，用户在终端里敲一行 `env` 就能看到 `ELLO_API_TOKEN` 和飞书 `LARK_APP_SECRET`；
2. 用户关掉终端标签页或停机时，如果只给 `zsh` 发一个 `SIGTERM`，它下面起的 `vite` / `pytest` 子进程会变成孤儿继续占着 3000/8000 端口；
3. **架构归属明确**：`ello` 的所有工作区 PTY 终端均由 **后端 Python `PtyManager`（`services/workspace/pty/`）托管真实伪终端**，前端仅通过 WebSocket 渲染 `xterm.js`，绝不在 Electron 渲染进程或主进程另起一套 PTY。

### 核心机制

- **凭据环境变量过滤器（`pty/env_filter.py`）**：`CredentialFilter` 在 `pty.fork()` / 启动 Shell 前清洗继承环境：
  - 精确剥离 `_EXACT_BLOCKED_ENV_NAMES`（涵盖 `ELLO_API_TOKEN`、`ELLO_RUN_TOKEN`、`ELLO_BRIDGE_URL`、`LARK_APP_SECRET`、`ONEBOT_ACCESS_TOKEN` 等 25+ 敏感键）；
  - 按前缀（`ELLO_`、`LARK_`、`ONEBOT_`、`QQ_ONEBOT_`、`CONNECTOR_`）+ 敏感词元（`TOKEN`/`SECRET`/`KEY`/`PASSWORD`/`AUTH`/`COOKIE`/`PRIVATE` 等）和后缀（`_APP_SECRET`、`_ENCRYPT_KEY` 等）兜底过滤，并同步联动 `SecretRegistry` 过滤已注册明文值。
- **进程树探测与进程组回收（`pty/process_tree.py`）**：每个 PTY 以独立会话/进程组启动，使用 `psutil` 探测活跃前台进程（供 UI 展示当前正在跑什么命令）；关闭终端或 `LifespanCoordinator` 停机时向整个进程组（PGID）投递信号（`SIGTERM` → 超时升级 `SIGKILL`），确保零孤儿进程。
- **双向 WebSocket 协议（`api/v1/terminals_ws.py`，`WS /v1/terminals/{tid}/ws`）**：
  - 建连走统一 `WebSocketManager` 鉴权（30s 一次性 `stream-ticket` 或常时 Bearer Token，鉴权失败以 `4401` 关闭，终端不存在以 `4404` 关闭）；
  - 建连后先按 `16KB` 分片（`_REPLAY_CHUNK_BYTES`）重放历史终端缓冲，再实时转发字节流；
  - **服务端 → 客户端**：原始二进制帧（PTY stdout/stderr 字节流），以及 JSON 控制帧 `{"type": "exit", "code": <int|null>}`、`{"type": "error", "code": "...", "message": "..."}`；
  - **客户端 → 服务端**：普通文本直接写入 PTY stdin，或发送结构化 JSON 控制帧：
    - `{"type": "resize", "cols": 120, "rows": 36}`
    - `{"type": "signal", "signal": "SIGINT"}`
    - `{"type": "input", "data": "ls -la\n"}`

```mermaid
sequenceDiagram
    participant UI as "前端 xterm.js"
    participant WS as "terminals_ws.py (WS /v1/terminals/{tid}/ws)"
    participant Pty as "PtyManager / PtySession"
    participant Filter as "CredentialFilter"
    participant Proc as "独立进程组 (zsh + 子进程)"

    UI->>WS: "WebSocket 建连 (stream-ticket / Bearer)"
    WS->>Pty: "校验终端存在并订阅输出队列"
    Pty-->>WS: "历史缓冲按 16KB 分片重放 (binary)"
    WS-->>UI: "恢复终端历史画面"

    Note over Pty,Proc: 创建终端时经 CredentialFilter 剥离 ELLO_*/LARK_* 等密钥后启动独立 PGID
    UI->>WS: "文本输入 或 JSON {type: 'resize'|'signal'|'input'}"
    WS->>Pty: "session.write() / resize() / send_signal()"
    Pty->>Proc: "写入 PTY master / ioctl TIOCSWINSZ / killpg"
    Proc-->>Pty: "stdout/stderr 字节流"
    Pty-->>WS: "binary 帧推送"
    WS-->>UI: "实时渲染"

    Note over Pty,Proc: 终端关闭 / Worktree 休眠 / LifespanCoordinator 停机
    Pty->>Proc: "signal_pgids_sync: SIGTERM -> 超时 SIGKILL"
    Pty-->>WS: "JSON {type: 'exit', code: ...}"
```

---

## 5. `PortScanner` 与 `FsWatcher`

- **端口发现器（`ports.py`、`ports_parser.py`）**：通过 `add_pid_provider()` 接入 `PtyManager` 等进程树来源，按 Worktree 扫描该进程树下监听的本机端口（支持带 TTL 的按 Worktree 缓存与 `psutil` 回退），自动在 UI 侧边栏展示可预览的本地服务地址。
- **引用计数文件监听器（`watcher.py`、`watcher_backends.py`）**：
  - 优先使用原生 `watchfiles` 后端，不可用时自动降级到轮询后端；
  - 按 Worktree 目录做引用计数（多人/多组件监听同一目录共享一个 Watcher），内置 **`250ms` 防抖聚合**（`DEFAULT_DEBOUNCE_MS`），自动忽略 `.git` 内部高频临时文件与常见依赖目录；
  - 变更批次一方面经 `RealtimeHub` 广播 `fs` 全局事件驱动文件树/Git 状态刷新，另一方面触发进程内注册的热加载回调（如 `MemoryHotReloader` 监听 `SOUL.md`/`MEMORY.md` 变更）。
