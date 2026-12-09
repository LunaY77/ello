# 多 Bot 群聊控制面 OpenAPI 与数据契约冻结规范（BE-Wave 3）

> **状态**：冻结（Frozen for BE-Wave 3）  
> **关联范围**：Issue #102（真实多 Bot 群聊后端 `/v1/bot-groups`），承接 PR #86 与 PR #101 前端群聊 UI 预留契约  
> **命名边界**：严格使用规范领域名 `bot_groups` / `bot_group_members` / `bot_group_messages`；严禁任何 `v2` 命名。

---

## 1. 领域分层与持久化表模型

多 Bot 群聊域由 3 张规范化表组成，通过外键关联 `bots`，删群仅级联清理群成员与群消息，**绝不删除或修改 `bots` 表记录**。

### 1.1 `bot_groups`（群聊主表）

| 字段 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `id` | `TEXT` | `PRIMARY KEY`（`bgrp_<ULID>`） | 不可变全局唯一群 ID |
| `name` | `TEXT` | `NOT NULL`, `length 1..120` | 群名称 |
| `reply_policy_kind` | `TEXT` | `NOT NULL DEFAULT 'bot'`, `CHECK (reply_policy_kind IN ('bot', 'all', 'mentioned_only'))` | 群默认回复路由策略种类 |
| `reply_policy_bot_id` | `TEXT NULL` | `FK -> bots.id ON DELETE SET NULL` | 当 `reply_policy_kind = 'bot'` 时指定的目标 Bot ID |
| `muted` | `INTEGER` | `NOT NULL DEFAULT 0`, `CHECK (muted IN (0, 1))` | 是否静音通知 |
| `unread` | `INTEGER` | `NOT NULL DEFAULT 0`, `CHECK (unread IN (0, 1))` | 是否有未读群消息 |
| `last_message_at` | `TEXT NULL` | 可空（UTC ISO 8601） | 最近一条群消息时间戳 |
| `revision` | `INTEGER` | `NOT NULL DEFAULT 1` | 乐观锁/变更版本号 |
| `created_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 创建时间 |
| `updated_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 最近更新时间 |

**索引**：
- `idx_bot_groups_activity (last_message_at DESC, updated_at DESC, id DESC)` — 支撑按活跃度排序的群列表查询。

### 1.2 `bot_group_members`（群成员有序关联表）

| 字段 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `group_id` | `TEXT` | `NOT NULL FK -> bot_groups.id ON DELETE CASCADE` | 所属群聊 ID |
| `bot_id` | `TEXT` | `NOT NULL FK -> bots.id ON DELETE CASCADE` | 成员 Bot ID（删除群仅清本表，绝不删除 Bot） |
| `position` | `INTEGER` | `NOT NULL DEFAULT 0`, `CHECK (position >= 0)` | 群内有序展示与默认回退位置 |
| `joined_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 入群时间 |

**主键与索引**：
- `PRIMARY KEY (group_id, bot_id)`
- `idx_bot_group_members_group_pos (group_id, position ASC, joined_at ASC)`
- `idx_bot_group_members_bot (bot_id)`

### 1.3 `bot_group_messages`（群消息持久化表）

| 字段 | 类型 | 约束 / 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `id` | `TEXT` | `PRIMARY KEY`（`bgmsg_<ULID>`） | 消息主键 |
| `group_id` | `TEXT` | `NOT NULL FK -> bot_groups.id ON DELETE CASCADE` | 所属群聊 ID |
| `sender_kind` | `TEXT` | `NOT NULL`, `CHECK (sender_kind IN ('user', 'bot'))` | 发言主体类型 |
| `sender_bot_id` | `TEXT NULL` | `FK -> bots.id ON DELETE SET NULL` | `sender_kind = 'bot'` 时指向发言 Bot |
| `sender_name` | `TEXT` | `NOT NULL` | 发言者展示名快照 |
| `content` | `TEXT` | `NOT NULL` | 消息正文（Markdown / 纯文本） |
| `reply_policy_json` | `TEXT NULL` | 可空 JSON | 用户消息发送时生效的 `reply_policy` 快照 |
| `mentioned_bot_ids_json` | `TEXT` | `NOT NULL DEFAULT '[]'` | 显式及解析出的 `@` 提及 Bot ID 列表 |
| `status` | `TEXT` | `NOT NULL DEFAULT 'completed'`, `CHECK (status IN ('pending', 'streaming', 'completed', 'failed'))` | 消息生命周期状态 |
| `error_message` | `TEXT NULL` | 可空 | 当 `status = 'failed'` 时的脱敏失败摘要 |
| `created_at` | `TEXT` | `NOT NULL`（UTC ISO 8601） | 创建时间 |

**索引**：
- `idx_bot_group_messages_group_created (group_id, created_at ASC, id ASC)` — 支撑稳定顺序键集分页。

---

## 2. 回复路由与安全回退规则

### 2.1 有效 `reply_policy` 自动回退

有效成员定义为 `enabled == 1 AND paused == 0 AND archived_at IS NULL` 的群成员。

1. `kind = 'all'` 或 `kind = 'mentioned_only'`：保持原策略不变。
2. `kind = 'bot'`：
   - 若 `bot_id` 仍在群成员中且处于有效状态（已启用、未暂停、未归档），返回 `{"kind": "bot", "bot_id": bot_id}`；
   - 若原 `bot_id` 已被移出群、硬删（`ON DELETE SET NULL`）、暂停、禁用或归档，自动回退到按 `position` 排序的首位有效成员 `{"kind": "bot", "bot_id": first_active.id}`；
   - 若群内无任何有效成员，自动回退为 `{"kind": "mentioned_only"}`。

### 2.2 消息响应 Bot 解析优先级

发送用户消息 `POST /v1/bot-groups/{group_id}/messages` 时，按以下严格优先级计算响应 Bot 列表（仅包含群内有效成员，去重保序）：

1. **显式 `mentioned_bot_ids` + 正文 `@handle` 提及**（最高优先级，覆盖 `reply_policy`）：
   - 先按请求 `mentioned_bot_ids` 顺序匹配群内有效成员；
   - 再扫描正文中的 `@<handle>`（大小写不敏感、词边界匹配）并追加尚未命中的群内有效成员；
   - 只要命中至少 1 位有效成员，立即返回该列表。
2. **有效 `reply_policy`**：
   - `mentioned_only`：返回空列表 `[]`（静默不触发任何 Bot）；
   - `all`：返回群内全部有效成员（按 `position` 升序）；
   - `bot`：返回目标有效 Bot `[target]`（不可用时按 2.1 规则回退）。

### 2.3 并发与容错

- 多 Bot 回复使用受界并发信号量（默认上限 `4`）并通过 `RunTaskRegistry` 统一托管后台协程生命周期（停机时有序取消，零游离任务）。
- 每个目标 Bot 独立执行、独立持久化回复消息；单个 Bot 失败时记录结构化日志并落盘 `status = 'failed'` 提示消息，不阻断同批其他 Bot 回复。

---

## 3. HTTP 控制面契约（`/v1/bot-groups`）

所有请求/响应模型遵循 `ConfigDict(frozen=True, extra="forbid")`，全部路由受 `require_auth` 与 `require_write_not_draining` 保护。

### 3.1 端点总览

| 方法 | 路径 | 说明 | 状态码 |
| :--- | :--- | :--- | :--- |
| `GET` | `/v1/bot-groups` | 列出所有群聊（含 `member_bot_ids`、有效 `reply_policy`、`last_message`、`unread`、`muted`） | `200` |
| `POST` | `/v1/bot-groups` | 创建群聊（校验至少 1 个有效未归档 Bot，默认 `reply_policy` 取首位有效成员） | `201` |
| `GET` | `/v1/bot-groups/{group_id}` | 读取单个群聊详情 | `200` |
| `PATCH` | `/v1/bot-groups/{group_id}` | 更新群名、成员列表、`reply_policy` 或 `muted`（成员变动自动执行策略回退） | `200` |
| `DELETE` | `/v1/bot-groups/{group_id}` | 删除群聊（级联清理成员与消息，绝不删除 Bot 本身） | `204` |
| `GET` | `/v1/bot-groups/{group_id}/messages` | 按 `(created_at ASC, id ASC)` 键集游标分页读取群消息（`cursor`, `limit` 1..200 默认 50） | `200` |
| `POST` | `/v1/bot-groups/{group_id}/messages` | 发送用户消息并按路由策略异步触发真实 Bot 回复 | `201` |
| `POST` | `/v1/bot-groups/{group_id}/read` | 标记群已读或未读（默认 `unread: false`） | `200` |

### 3.2 核心 DTO 契约

```ts
type GroupReplyPolicy =
  | { kind: "bot"; bot_id: string }
  | { kind: "all" }
  | { kind: "mentioned_only" };

type BotGroupMessageSenderKind = "user" | "bot";
type BotGroupMessageStatus = "pending" | "streaming" | "completed" | "failed";

interface BotGroupLastMessagePreview {
  id: string;
  sender_kind: BotGroupMessageSenderKind;
  sender_bot_id: string | null;
  sender_name: string;
  content: string;
  status: BotGroupMessageStatus;
  created_at: string;
}

interface BotGroupView {
  id: string;
  name: string;
  member_bot_ids: string[];
  reply_policy: GroupReplyPolicy;
  muted: boolean;
  unread: boolean;
  last_message: BotGroupLastMessagePreview | null;
  last_message_at: string | null;
  revision: number;
  created_at: string;
  updated_at: string;
}

interface BotGroupListResponse {
  items: BotGroupView[];
}

interface BotGroupMessageView {
  id: string;
  group_id: string;
  sender_kind: BotGroupMessageSenderKind;
  sender_bot_id: string | null;
  sender_name: string;
  content: string;
  reply_policy: GroupReplyPolicy | null;
  mentioned_bot_ids: string[];
  status: BotGroupMessageStatus;
  error_message: string | null;
  created_at: string;
}

interface BotGroupMessageListResponse {
  items: BotGroupMessageView[];
  next_cursor: string | null;
  has_more: boolean;
}

interface SendBotGroupMessageResponse {
  message: BotGroupMessageView;
  effective_reply_policy: GroupReplyPolicy;
  dispatched_bot_ids: string[];
}
```

---

## 4. 实时事件与错误码契约

### 4.1 Global Delta SSE 增量事件（`GET /v1/events/stream`）

`bot_group` 与 `bot_group_message` 纳入 `KNOWN_GLOBAL_ENTITIES` 与 `_DB_TRACKED_GLOBAL_ENTITIES`，经 `change_events` 持久化后由全局总线权威广播（单调 `seq`，支持 `Last-Event-ID` 断点续传与 `/v1/events/changes` 兜底轮询）：

| SSE `event` 名 | `entity` | `op` | `scope` | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `bot_group.created` | `bot_group` | `created` | `{"group_id": id}` | 群聊创建 |
| `bot_group.updated` | `bot_group` | `updated` | `{"group_id": id}` | 群名/成员/策略/静音/已读/最新消息时间变更 |
| `bot_group.deleted` | `bot_group` | `deleted` | `{"group_id": id}` | 群聊删除 |
| `bot_group.message.created` | `bot_group_message` | `created` | `{"group_id": group_id, "message_id": id}` | 用户或 Bot 新消息落盘 |
| `bot_group.message.updated` | `bot_group_message` | `updated` | `{"group_id": group_id, "message_id": id}` | 消息状态更新 |

### 4.2 领域错误码

| HTTP 状态码 | `error.code` | 触发条件 |
| :--- | :--- | :--- |
| `400` | `INVALID_REQUEST` | 成员列表为空、`reply_policy.bot_id` 不在群成员中、非法分页游标、或互斥参数同时传入 |
| `404` | `RESOURCE_NOT_FOUND` | 目标 `bot_group` 或指定的 `bot_id` 不存在 / 已归档 |
| `422` | `VALIDATION_ERROR` | 请求体字段类型或长度校验失败 |
| `503` | `SERVER_DRAINING` | 服务端正在优雅停机排水，拒绝写请求 |
