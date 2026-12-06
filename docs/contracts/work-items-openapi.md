# Work Items 控制面 OpenAPI 与数据契约冻结规范（BE-Wave 2 基线）

> **状态**：冻结（Frozen for BE-Wave 2）  
> **关联范围**：`C26`（Bot 工作项与 Soul 面板）、`C27`（Mission Control 全局工作项总控）  
> **命名边界**：严格区分工作项域（`work_items`）与人工审批/待办域（`inbox_items`）；严禁任何 `v2` 命名；浏览器标识统一使用 `browser_tab_id`。  
> **本波次边界（BE-Wave 1）**：仅冻结本契约与 Schema 规范，**不在 BE-Wave 1 落地数据库表与迁移**；完整 DB 迁移与服务实现留待 BE-Wave 2。

---

## 1. 领域分层与实体模型（零双轨审批态）

工作项域由 4 张规范化表组成，通过外键与只读投影联动 `inbox_items` 和 `swarm_tasks`，**严禁在 `work_items` 中复制或双轨维护审批状态**：

### 1.1 `work_items`（工作项主表）

| 字段 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `id` | `TEXT` | `PRIMARY KEY`（`witem_<ULID>`） | 不可变全局唯一主键 |
| `parent_item_id` | `TEXT NULL` | `FK -> work_items.id ON DELETE RESTRICT` | 父工作项 ID，最大树深受 `MAX_ITEM_TREE_DEPTH = 3` 强约束 |
| `depth` | `INTEGER` | `NOT NULL DEFAULT 1`, `CHECK (depth >= 1 AND depth <= 3)` | 节点层级（根项 `1`，子项 `2`，孙项 `3`） |
| `owner_bot_id` | `TEXT` | `NOT NULL FK -> bots.id ON DELETE RESTRICT` | 当前负责该工作项的 Bot |
| `origin_bot_id` | `TEXT NULL` | `FK -> bots.id ON DELETE SET NULL` | 发起/委派来源 Bot（人类发起时为 `NULL`） |
| `project_id` | `TEXT NULL` | `FK -> projects.id ON DELETE SET NULL` | 可选所属项目 |
| `worktree_id` | `TEXT NULL` | `FK -> worktrees.id ON DELETE SET NULL` | 可选关联 Worktree |
| `session_id` | `TEXT NULL` | `FK -> sessions.id ON DELETE SET NULL` | 可选关联主执行会话 |
| `swarm_task_id` | `TEXT NULL` | `FK -> swarm_tasks.id ON DELETE SET NULL` | 可选关联 Swarm 派发任务（投影联动，不复制执行态） |
| `title` | `TEXT` | `NOT NULL`, `length 1..240` | 一句话人话标题 |
| `description` | `TEXT` | `NOT NULL DEFAULT ''` | Markdown 详情说明 |
| `done_means` | `TEXT` | `NOT NULL DEFAULT ''` | 明确完成定义 |
| `status` | `TEXT` | `CHECK (status IN ('planned', 'in_progress', 'needs_you', 'waiting', 'done', 'cancelled'))` | 工作项状态机 |
| `waiting_note` | `TEXT NULL` | 可空 | `status = 'waiting'` 时的外部等待说明 |
| `priority` | `TEXT` | `CHECK (priority IN ('p0', 'p1', 'p2', 'p3')) DEFAULT 'p2'` | 优先级 |
| `revision` | `INTEGER` | `NOT NULL DEFAULT 1` | 乐观锁版本号 |
| `created_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 创建时间 |
| `updated_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 最近更新时间 |
| `closed_at` | `TEXT NULL` | `done` / `cancelled` 时置位 | 终态时间 |

**核心索引**：
- `idx_work_items_keyset (updated_at DESC, id DESC)` — 支撑全局键集游标分页；
- `idx_work_items_owner_status (owner_bot_id, status, updated_at DESC)` — 支撑 `C26` 单 Bot 工作项视图；
- `idx_work_items_parent (parent_item_id, created_at ASC)` — 支撑父子树与聚合进度环计算；
- `idx_work_items_swarm_task (swarm_task_id) WHERE swarm_task_id IS NOT NULL`。

### 1.2 `work_item_comments`（工作项进展与决策评论表）

| 字段 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `id` | `TEXT` | `PRIMARY KEY`（`wicmt_<ULID>`） | 评论主键 |
| `item_id` | `TEXT` | `NOT NULL FK -> work_items.id ON DELETE CASCADE` | 所属工作项 |
| `author_kind` | `TEXT` | `CHECK (author_kind IN ('user', 'bot', 'system'))` | 发言主体类型 |
| `author_bot_id` | `TEXT NULL` | `FK -> bots.id ON DELETE SET NULL` | `author_kind = 'bot'` 时必填 |
| `body` | `TEXT` | `NOT NULL`, `length 1..16000` | Markdown 正文 |
| `attachments_json` | `TEXT` | `NOT NULL DEFAULT '[]'` | 附件/截图引用列表 |
| `created_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 创建时间 |

### 1.3 `work_item_links`（工作项外部资源与审批/会话关联表）

| 字段 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `id` | `TEXT` | `PRIMARY KEY`（`wilnk_<ULID>`） | 关联主键 |
| `item_id` | `TEXT` | `NOT NULL FK -> work_items.id ON DELETE CASCADE` | 所属工作项 |
| `link_kind` | `TEXT` | `CHECK (link_kind IN ('session', 'inbox_item', 'swarm_task', 'swarm_dispatch', 'github_pr', 'github_issue', 'browser_tab', 'url'))` | 关联目标类型 |
| `target_ref` | `TEXT` | `NOT NULL` | 对应实体 ID（如 `inb_...`、`btab_...`）或规范 URL |
| `inbox_item_id` | `TEXT NULL` | `FK -> inbox_items.id ON DELETE SET NULL` | 当 `link_kind = 'inbox_item'` 时强绑定外键，支撑只读审批投影 |
| `label` | `TEXT` | `NOT NULL DEFAULT ''` | 可选展示标签 |
| `created_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 创建时间 |

> **零双轨审批态铁律**：当工作项关联一个或多个 `pending` 状态的 `inbox_items`（通过 `work_item_links.inbox_item_id` 或同一 `session_id` 外键关联）时，`WorkItemView` 仅以只读聚合字段 `pending_inbox_count: int` 与 `pending_inbox_ids: tuple[str, ...]` 实时投影；任何审批决议一律仍经 `POST /v1/inbox/{item_id}/resolve` 执行，绝不在 `/v1/items` 中复制或改写 `inbox_items.state`。

### 1.4 `item_dependencies`（工作项 DAG 依赖边表）

```sql
CREATE TABLE item_dependencies (
    item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    depends_on_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (item_id, depends_on_item_id),
    CHECK (item_id <> depends_on_item_id)
);
CREATE INDEX idx_item_dependencies_depends_on ON item_dependencies (depends_on_item_id);
```

---

## 2. 安全与一致性硬约束

1. **最大树深 `MAX_ITEM_TREE_DEPTH = 3`**：
   - 创建或重新挂载 `parent_item_id` 时，在 `BEGIN IMMEDIATE` 事务内校验父链深度与子树高度之和 `<= 3`；超限返回 `400 ITEM_TREE_DEPTH_EXCEEDED`。
   - 严禁父子成环（`item_id == parent_item_id` 或 `parent_item_id` 位于当前节点子树内），违者返回 `409 ITEM_HIERARCHY_CYCLE`。
2. **DAG 依赖自环与有界环检测**：
   - 数据库层强制 `CHECK (item_id <> depends_on_item_id)`；
   - 写入 `(item_id, depends_on_item_id)` 前必须在 `BEGIN IMMEDIATE` 写事务内从 `depends_on_item_id` 出发执行有界 BFS/DFS（单节点出边上限 `MAX_ITEM_DEPENDENCIES_PER_NODE = 32`、遍历节点访问上限 `MAX_DAG_TRAVERSAL_NODES = 512`），若可达 `item_id` 则拒绝写入并返回 `409 ITEM_DEPENDENCY_CYCLE`（附 `cycle_path: list[str]`）。
3. **聚合进度环口径（`C27`）**：
   - `progress_summary = { total: int, done: int, in_progress: int, needs_you: int, waiting: int, cancelled: int }`；
   - **明确口径**：`cancelled` 子项不计入进度环分母（即完成率分母为 `total - cancelled`，当分母为 0 时进度为 `0.0`）。
4. **全局列表键集游标分页**：
   - `GET /v1/items` 严格采用 `(updated_at DESC, id DESC)` 键集游标（Base64URL 编码），禁止 `OFFSET` 深翻页；`limit` 范围为 `[1, 200]`，默认 `50`。
5. **跨 Bot 作用域强校验（`/internal/v1/items/*`）**：
   - 所有内部 Bot 调起接口（`/internal/v1/items/*`）必须复用 `ello.services.swarm.guard` 作用域守卫，结合 `RunTokenRegistry` 签发的 `run_token` 校验 `caller_bot_id` 与 `caller_session_id`：
     - Bot 仅可读写 `owner_bot_id == caller_bot_id`、`origin_bot_id == caller_bot_id` 或同 `swarm_id` 内获授权的工作项；
     - 越权读写或越权关闭他人工作项返回 `403 WORK_ITEM_SCOPE_FORBIDDEN`。
6. **乐观锁与幂等**：
   - 所有 `PATCH /v1/items/{item_id}` 强制携带 `expected_revision: int >= 1`，冲突返回 `409 REVISION_CONFLICT`；
   - `POST /v1/items` 与 `POST /v1/items/{item_id}/comments` 支持 `Idempotency-Key` 请求头。

---

## 3. HTTP 控制面契约（`/v1/items/*`）

所有请求/响应模型遵循 `ConfigDict(frozen=True, extra="forbid")`、纯 string ID 与 UTC ISO 8601 时间戳。

### 3.1 端点总览

| 方法 | 路径 | 说明 | 状态码 |
| :--- | :--- | :--- | :--- |
| `GET` | `/v1/items` | 键集游标分页列举工作项（支持 `status`、`owner_bot_id`、`origin_bot_id`、`project_id`、`parent_item_id`、`root_only`、`q`、`cursor`、`limit`） | `200` |
| `POST` | `/v1/items` | 创建工作项（支持 `Idempotency-Key` 与可选 `parent_item_id` / `depends_on_item_ids`） | `201` |
| `GET` | `/v1/items/{item_id}` | 读取工作项详情（含子项摘要、依赖列表、关联链接与只读 `pending_inbox_ids` 投影） | `200` |
| `PATCH` | `/v1/items/{item_id}` | 按 `expected_revision` 乐观锁更新标题、状态、`waiting_note`、负责人或父节点 | `200` |
| `DELETE` | `/v1/items/{item_id}` | 删除或取消工作项（存在未终态子项或阻塞依赖时需显式参数或返回 `409`） | `204` |
| `GET` | `/v1/items/{item_id}/comments` | 按 `(created_at ASC, id ASC)` 游标分页读取工作项评论 | `200` |
| `POST` | `/v1/items/{item_id}/comments` | 追加评论（支持 `Idempotency-Key`） | `201` |
| `POST` | `/v1/items/{item_id}/links` | 绑定关联资源（`session` / `inbox_item` / `swarm_task` / `browser_tab` / `github_pr` 等） | `201` |
| `DELETE` | `/v1/items/{item_id}/links/{link_id}` | 解除单条资源关联 | `204` |
| `POST` | `/v1/items/{item_id}/dependencies` | 添加依赖边 `depends_on_item_id`（`BEGIN IMMEDIATE` 有界环检测） | `201` |
| `DELETE` | `/v1/items/{item_id}/dependencies/{depends_on_item_id}` | 移除依赖边 | `204` |

### 3.2 核心 DTO 契约

```ts
type WorkItemStatus = "planned" | "in_progress" | "needs_you" | "waiting" | "done" | "cancelled";
type WorkItemPriority = "p0" | "p1" | "p2" | "p3";
type WorkItemLinkKind =
  | "session"
  | "inbox_item"
  | "swarm_task"
  | "swarm_dispatch"
  | "github_pr"
  | "github_issue"
  | "browser_tab"
  | "url";

interface WorkItemProgressSummary {
  total: number;
  done: number;
  in_progress: number;
  needs_you: number;
  waiting: number;
  cancelled: number; // 不计入完成率分母
}

interface WorkItemView {
  id: string;
  parent_item_id: string | null;
  depth: number; // 1..3
  owner_bot_id: string;
  owner_bot_handle: string;
  origin_bot_id: string | null;
  origin_bot_handle: string | null;
  project_id: string | null;
  worktree_id: string | null;
  worktree_branch: string | null;
  session_id: string | null;
  swarm_task_id: string | null;
  title: string;
  description: string;
  done_means: string;
  status: WorkItemStatus;
  waiting_note: string | null;
  priority: WorkItemPriority;
  pending_inbox_count: number; // 来自 inbox_items 的只读投影
  pending_inbox_ids: string[];
  blocked_by_item_ids: string[]; // 未处于 done 的上游依赖 ID
  progress: WorkItemProgressSummary;
  revision: number;
  created_at: string;
  updated_at: string;
  closed_at: string | null;
}

interface WorkItemListResponse {
  items: WorkItemView[];
  next_cursor: string | null;
  has_more: boolean;
}
```

### 3.3 内部 Bot 接口（`/internal/v1/items/*`）

- `POST /internal/v1/items`：由运行中 Bot 创建工作项（`owner_bot_id` 默认 `caller_bot_id`）；
- `PATCH /internal/v1/items/{item_id}`：由获权 Bot 更新自身工作项状态与进展；
- `POST /internal/v1/items/{item_id}/comments`：追加 Bot 评论；
- `POST /internal/v1/items/{item_id}/links`：绑定 `session` / `swarm_dispatch` / `github_pr` 等链接；
- 鉴权：必须经 `RunTokenRegistry` + `swarm/guard.py` 校验调用者身份与 Swarm/Bot 作用域。

---

## 4. 实时事件与错误码契约

### 4.1 Global Delta SSE 增量事件

- 实体名：`work_item`（BE-Wave 2 加入 `KNOWN_GLOBAL_ENTITIES` 与 `_DB_TRACKED_GLOBAL_ENTITIES`）；
- 事件名：`work_item.updated`（`op: "created" | "updated" | "deleted"`）；
- `scope` 至少包含 `{"bot_id": owner_bot_id, "item_id": id}`（可选 `project_id`、`session_id`）。

### 4.2 领域错误码

| HTTP 状态码 | `error.code` | 触发条件 |
| :--- | :--- | :--- |
| `400` | `ITEM_TREE_DEPTH_EXCEEDED` | 创建或重挂父节点导致树深超过 `MAX_ITEM_TREE_DEPTH = 3` |
| `403` | `WORK_ITEM_SCOPE_FORBIDDEN` | `/internal/v1/items/*` 跨 Bot 越权读写或关闭 |
| `404` | `RESOURCE_NOT_FOUND` | 目标 `work_item`、`parent_item_id` 或 `depends_on_item_id` 不存在 |
| `409` | `ITEM_DEPENDENCY_CYCLE` | `item_dependencies` 写入将形成自环或有向环（`details.cycle_path`） |
| `409` | `ITEM_HIERARCHY_CYCLE` | `parent_item_id` 变更将形成父子环 |
| `409` | `REVISION_CONFLICT` | `PATCH /v1/items/{item_id}` 携带过期 `expected_revision` |
| `409` | `IDEMPOTENCY_CONFLICT` | 同 `Idempotency-Key` 提交了不同请求体 |
