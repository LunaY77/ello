# 本机 Internal Agent Bridge 与独立 `ello` CLI

> **Agent 速查卡**
> - **源码入口**：`idl/internal/*.proto`（4 份内部契约）、`server/biz/app/internal_bridge.go`、`server/biz/app/run_token_store.go`、`server/biz/router/agentbridge/`、`server/biz/handler/agentbridge/`、`cli/`（独立模块：`cmd/ello/main.go`、`internal/{api,commands,output,transport}`）
> - **关键协议与规模**：独立的本机内部 Hertz 监听器承载 **36 条 `/internal/v1/*` 路由**（0 条泄漏至公开端口与 `docs/openapi.json`）；零 `server/` 依赖的独立 `ello` 二进制内置 **48 条可执行子命令**
> - **不可违反的边界**：Internal Agent Bridge 严禁绑定公网地址（仅限回环地址默认 `127.0.0.1:0` 或 `0600` 权限 `unix://` UDS）；每个子进程仅获发单 Run 专属 `ELLO_RUN_TOKEN`，Run 结束立即吊销；绝不向子进程透传主控 `ELLO_API_TOKEN`；`cli/go.mod` 严禁依赖 `server/`，且不含 `serve` 或 `db migrate`
> - **核心验证命令**：`cd cli && CGO_ENABLED=0 go test -count=1 ./...` 与 `cd server && CGO_ENABLED=0 go test -count=1 ./biz/handler/agentbridge/... ./biz/app/...`

---

## 1. 为什么物理隔离 Internal Agent Bridge 与独立 `ello` CLI

如果直接把主控 `ELLO_API_TOKEN` 交给外部 CLI 子进程（Claude / Codex / Agy），任何受 Prompt Injection 影响的命令都可以修改全局设置、删除其他 Bot 或跨项目偷看记忆。

Ello 通过两层物理隔离彻底消除越权面：
1. **独立的本机 Internal Agent Bridge 监听（`server/biz/app/internal_bridge.go`）**：
   - 与公开 `/v1/*` Hertz 引擎完全分离，仅挂载 `agentbridge` 域的 36 条 `/internal/v1/*` 路由，绝不出现在公开端口与 `docs/openapi.json` 中；
   - 默认监听 `127.0.0.1:0`（操作系统动态分配空闲回环端口），也支持显式指定 `unix://<path>`（Unix 平台自动 `chmod 0600`）；若配置为非回环地址（如 `0.0.0.0`），启动阶段直接报错拒绝。
2. **零服务端依赖的独立 `ello` CLI（`cli/` 模块）**：
   - 独立维护 `cli/go.mod`，仅依赖 `github.com/spf13/cobra` 与 Go 标准库 `net/http`（支持回环 HTTP 与 `unix://` UDS，由 `cli/internal/transport/` 实现），零 `server/` / GORM / SQLite / Hertz 依赖；
   - 客户端层同样强制校验桥接地址必须为回环或 UDS，拒绝将 `ELLO_RUN_TOKEN` 发往外部网络。

---

## 2. 单 Run 临时令牌与子进程最小环境注入

每次外部引擎启动 Run 时，`app.MintRunSubprocessEnv` 向 `RunTokenStore` 签发高熵一次性 `ELLO_RUN_TOKEN` 并绑定不可变 `InternalCallerScope`（`RunID`、`SessionID`、`BotID`、`ProjectID`），仅向子进程注入最小运行环境变量：

| 环境变量 | 作用 | 生命周期与边界 |
| :--- | :--- | :--- |
| `ELLO_INTERNAL_URL` | 本机桥接地址（`http://127.0.0.1:<port>` 或 `unix://<path>`） | 仅本机可达 |
| `ELLO_RUN_TOKEN` | 单次 Run 专属临时凭据 | Run 进入任何终态立即 `Revoke`，停机时全量清空 |
| `ELLO_RUN_ID` | 当前执行 ID（`run_<ULID>`） | 绑定审计与子进程身份核验 |
| `ELLO_SESSION_ID` | 当前所属会话 ID（`sess_<ULID>`） | 限制会话级操作作用域 |
| `ELLO_BOT_ID` | 当前执行 Bot ID（`bot_<ULID>`） | 强制校验记忆/工作项/邮箱/Swarm 归属权限 |
| `ELLO_PROJECT_ID` | 当前会话关联项目 ID（存在时注入） | 限制项目级记忆与工作区操作范围 |

```mermaid
sequenceDiagram
    participant App as "ello-server (MintRunSubprocessEnv)"
    participant Store as "RunTokenStore"
    participant Sub as "外部子进程 (运行 ello ask --wait)"
    participant Bridge as "Internal Agent Bridge (/internal/v1/ask)"
    participant Inbox as "InboxService"

    App->>Store: "Issue(InternalCallerScope, TTL) -> ELLO_RUN_TOKEN"
    App->>Sub: "拉起子进程（清洗敏感环境 + 仅注入最小 Run 环境）"
    Sub->>Bridge: "POST /internal/v1/ask (Bearer ELLO_RUN_TOKEN)"
    Bridge->>Store: "Verify(token) -> 解析不可变 Scope"
    Bridge->>Inbox: "落库 choice 待办 -> Run 切 waiting_for_user 并释放并发槽"
    Note over Inbox: 人类用户在 UI/IM 选择选项并确认
    Inbox-->>Bridge: "唤醒并返回选择结果"
    Bridge-->>Sub: "200 JSON 响应"
    Sub-->>App: "子进程退出"
    App->>Store: "cleanup(): Revoke(token) 立即作废"
```

---

## 3. 36 条 `/internal/v1/*` 内部契约与 `ello` 48 条可执行子命令全景

### 3.1 4 份内部 Protobuf（36 条路由）

| IDL 文件 | 路由数 | 覆盖的 `/internal/v1/*` 能力 |
| :--- | :---: | :--- |
| `idl/internal/agent_bridge.proto` | **21** | `ask`（1）、`bots/offer`（1）、`items` CRUD/评论/链接（6）、`memory` 检索/读/写（3）、`workbench` 浏览器/文件/终端/暂存/列表/清理（6）、`worktree` 列表/创建/释放/移交（4） |
| `idl/internal/automation_bridge.proto` | **1** | `POST /internal/v1/browser/:action`（统一承接标签页、打开、快照、动作、批处理、关闭与人工接力恢复） |
| `idl/internal/connector_bridge.proto` | **4** | `github/status`、`github/pr`、`POST github/watch-pr`、`DELETE github/watch-pr/:wait_id` |
| `idl/internal/orchestrate_bridge.proto` | **10** | `swarm`（`spawn`/`status`/`reassign`/`complete`/`submit`/`review`，6 条）与 `mail`（`send`/`ask`/`inbox`/`reply`，4 条） |

### 3.2 独立 `ello` CLI 48 条可执行子命令分组（`cli/internal/commands/`）

`ello` 同时面向本机人类用户（对接 `/v1/*`）与外部 Agent 子进程（对接 `/internal/v1/*`），全量共 48 条带 `RunE` 的可执行子命令：

| 命令组 | 子命令清单 | 目标通道 |
| :--- | :--- | :--- |
| **基础与诊断（6）** | `version`、`token`、`config check`、`doctor`、`devices list`、`devices revoke <device_id>` | 本地配置 / 公开 `/v1/*` |
| **Bot 管理（2）** | `bot list`、`bot create` | 公开 `/v1/*` / 内部 `bots/offer` |
| **记忆与提问（4）** | `memory search`、`memory read`、`memory write`、`ask` | `/internal/v1/memory/*`、`/internal/v1/ask` |
| **工作项（5）** | `items list`、`items show <item_id>`、`items create`、`items update <item_id>`、`items done <item_id>` | `/internal/v1/items/*` |
| **工作树与工作台（10）** | `worktree list`、`worktree create`、`worktree release <worktree_id>`、`worktree handover <worktree_id>`、`space terminal run`、`space browser open`、`space file open`、`space stage`、`space list`、`space cleanup` | `/internal/v1/worktree/*`、`/internal/v1/workbench/*` |
| **受管浏览器（7）** | `browser tabs`、`browser open`、`browser snapshot`、`browser action`、`browser batch`、`browser close`、`browser handoff-resume` | `/internal/v1/browser/:action` |
| **Swarm 与邮箱（10）** | `swarm spawn`、`swarm status`、`swarm reassign`、`swarm submit`、`swarm review`、`swarm complete`、`mail send`、`mail ask`、`mail inbox`、`mail reply` | `/internal/v1/swarm/*`、`/internal/v1/mail/*` |
| **GitHub 集成（4）** | `github status`、`github pr-view <ref>`、`github watch-pr <subject>`、`github unwatch <wait_id>` | `/internal/v1/github/*` |

---

## 4. 面向 Agent 自纠错的结构化输出与路径防线

- **结构化 JSON 优先（`cli/internal/output/output.go`）**：默认支持 `--json` 机器可读输出，非 TTY 环境自动关闭颜色与进度装饰；业务参数校验失败时由 `runtime.go` 发出 `VALIDATION_ERROR`（Cobra 命令行标志解析失败则由 `root.go` 发出 `INVALID_ARGS`），统一以非零退出码返回带精准 `usage_hint` 的错误包，帮助模型一次修正参数：
  ```json
  {
    "ok": false,
    "error_code": "VALIDATION_ERROR",
    "message": "query is required",
    "usage_hint": "ello memory search --query '<keywords>' [--scope bot|project|personal] [--limit 10] --json"
  }
  ```
- **跨平台本地路径保护（`cli/internal/commands/pathguard*.go`）**：涉及本地工作区或配置路径的 CLI 命令内置与服务端一致的路径安全检查（拒绝 NTFS Junction 越界、扩展前缀绕过与非法控制字符）。
