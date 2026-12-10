# 全栈开发实战：一条消息的全链路与新增功能 8 步走

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/`（`models/`、`services/`、`api/v1/`、`core/database.py`、`services/realtime/`）；`client/packages/app/src/`（`api/`、`testing/fake-backend.ts`）；`client/packages/app/scripts/fake-backend.ts`
> - **核心职责**：用端到端视角串讲一次用户发消息如何穿越前后端与双通道 SSE 最终落盘；给出新增全栈功能的 8 步标准 Checklist 与线上 3 步日志串查法。
> - **不可违反的边界**：每次改完公开 API 必须执行 `make openapi` 并重新生成前端 `schema.d.ts`；前端存在**两份** fake-backend（单测与 E2E/Storybook），新增端点必须同步更新两份；禁止在 `db.uow()` 事务内调用 LLM 或外部网络。
> - **相关文档**：[服务端控制面](../backend/control-plane.md) · [前端与桌面端架构](../frontend/client-architecture.md) · [配置、错误码与可观测性](../operations/config-errors-and-observability.md) · [开发与验收 SOP](../sop/development-and-qa.md)
> - **验证命令**：`cd python && uv run pytest tests/integration/test_control_plane_assembly.py -q`

---

## 1. 一条消息的全链路：从按下回车到终态落盘

当你在 Web 或 Electron 界面里敲下一条消息并按下回车，这条消息会穿过 5 个环节，通过**两条独立的 SSE 通道**把流式文字和结构化状态分别推回界面，最后用持久化后的完整历史替换掉临时草稿。

```mermaid
sequenceDiagram
    autonumber
    participant UI as "React UI (Composer / Transcript)"
    participant Proxy as "HTTP / Electron 主进程代理"
    participant API as "FastAPI /v1/sessions/{sid}/messages"
    participant Svc as "SessionService & RunScheduler"
    participant DB as "SQLite (uow.track) & JSONL v4"
    participant Harness as "Native / Claude / Codex / Agy"
    participant SSE as "双通道 SSE (Global Delta + Session Stream)"

    UI->>UI: "乐观插入 outgoing(client_id) 占位消息"
    UI->>Proxy: "POST /v1/sessions/{sid}/messages (携带 Idempotency-Key)"
    Proxy->>API: "透传 Bearer Token 与 W3C traceparent"
    API->>Svc: "校验会话锁、权限与输入"
    Svc->>DB: "uow 写入 user 节点 + change_events (session_delta)"
    Svc->>Harness: "获取 ConcurrencyGate 槽位并启动 Run"
    API-->>UI: "202 / 200 返回 message + run_id"

    par 通道 A: Global Delta SSE (/v1/events/stream)
        DB-->>SSE: "推送实体增量 (session/run 状态变更, cursor)"
        SSE-->>UI: "ChangeSyncBridge 触发 TanStack Query 精准失效"
    and 通道 B: Per-Session SSE (/v1/sessions/{sid}/stream)
        loop 模型流式输出 & 工具调用
            Harness-->>SSE: "推送 text/reasoning delta 与 tool 事件"
            SSE-->>UI: "实时更新内存 drafts (不碰持久化 transcript)"
        end
    end

    Harness-->>Svc: "Run 终态 (completed / failed / cancelled)"
    Svc->>DB: "追加 assistant/tool 节点至 .v4.jsonl + SQLite + uow.track()"
    DB-->>SSE: "推送 run 终态 delta"
    SSE-->>UI: "清理 outgoing 与 drafts，整步刷新持久化 transcript"
```

记住三个最容易踩坑的设计直觉：
1. **为什么要拆“双通道 SSE”？** Global Delta SSE（`/v1/events/stream`）只传轻量元数据变更（会话列表、未读数、审批数量、Run 状态），靠游标保证断线重连不丢状态；Per-Session SSE（`/v1/sessions/{sid}/stream`）专职承载高吞吐的流式 token 与工具卡片，写入前端内存 `drafts`。两者互不阻塞。
2. **`outgoing(client_id)` 与 `drafts` 都是临时视图**：发送瞬间前端先用 `client_id` 乐观渲染 `outgoing`；流式期间把增量画进 `drafts`；一旦 Run 结束、后端把最终节点写入 `.v4.jsonl` 和 SQLite，前端会用权威的 `transcript` 整步替换，彻底避免“重复消息”或“半截草稿残留”。
3. **Electron 与 Web 的网络差异**：Electron 渲染进程走主进程代理访问后端，不走浏览器 CORS；Web 浏览器直连后端，因此受 `[api].cors_origins` 约束。

---

## 2. 新增一个全栈功能的 8 步 Checklist

以“为 Bot 或 Session 新增一个带持久化和前端展示的字段/接口”为例，按以下 8 步推进，能避开 90% 的联调返工：

| 步骤 | 目标位置 | 必须完成的动作 | 常见踩坑 |
| :-: | :--- | :--- | :--- |
| **1. 数据层与迁移** | `python/packages/ello/src/ello/models/` + `migrations/` | 在对应领域 ORM 表加列/建表，并生成 Alembic 迁移脚本 | 忘了把新表导入 `models/__init__.py`，导致 Alembic 扫描不到 |
| **2. 领域服务与事件追踪** | `python/packages/ello/src/ello/services/<domain>/` | 在 `async with self._db.uow() as uow:` 内完成 DB 变更，**务必调用 `uow.track(entity, action, id, scope=..., revision=...)`** 写入 `change_events` | 漏写 `uow.track()` 会导致前端 Global SSE 收不到增量，必须手动 F5 才刷新；在 `uow` 里做网络请求会触发 `SlowTransactionError` |
| **3. Schema、依赖与薄路由** | `schemas/`、`api/deps.py`、`api/v1/<domain>.py` | 定义 Pydantic `Request`/`Response`（`extra="forbid"`），在 `deps.py` 暴露依赖，路由层只做参数绑定与调用 Service | 不要在路由里直接拼 SQL 或吞异常；领域错误一律抛 `DomainError` 子类 |
| **4. 同步 OpenAPI 契约** | `docs/openapi.json` | 在仓库根目录运行 `make openapi` | 漏跑会导致 CI 的 OpenAPI 漂移检查失败 |
| **5. 生成前端强类型** | `client/packages/app/src/api/schema.d.ts` | 运行 `pnpm --dir client --filter @ello/app gen:api` | 严禁手改 `schema.d.ts`；前端所有 API 封装应直接引用生成的 `paths` / `components` 类型 |
| **6. 同步更新两份 Fake Backend** | `client/packages/app/src/testing/fake-backend.ts`（单测）<br>`client/packages/app/scripts/fake-backend.ts`（E2E/Storybook） | **两份 mock 都要加上新路由与默认响应** | 只改了其中一份是最常见的隐形坑：单测全绿但 Storybook 或 Playwright 冒烟 404 |
| **7. 接入实时同步与查询缓存** | `client/packages/app/src/`（`ChangeSyncBridge` + TanStack Query） | 编写 Query Hook 消费新接口，并在 `ChangeSyncBridge` 里把步骤 2 发的 `entity` 变更映射到对应 `queryKey` 失效 | 写操作成功后忘记处理乐观锁 `expected_revision` 与 `409 REVISION_CONFLICT` 提示 |
| **8. 分层测试验证** | 见下表 | 按“单测 → Storybook → Mock 冒烟 → 全栈冒烟 → 真实模型”逐层验证 | 别一上来就跑真模型 E2E，先把离线层跑绿再测真后端 |

### 步骤 8 分层测试命令速查

```bash
# L1：后端全量离线门禁（Ruff + Pyright strict + pytest）
make python-check

# L2：前端类型检查 + ESLint + 单元测试 + 构建
make client-check

# L3：Storybook 亮/暗双主题渲染与无障碍巡检（改 UI 时必跑）
make storybook-check

# L4：Web 对着 scripts/fake-backend.ts 的离线 Playwright 冒烟
./scripts/run-smoke.sh            # 或 make app-smoke

# L5：前后端真联调离线全栈冒烟（真实 ello serve + 真实 SQLite）
./scripts/run-fullstack-smoke.sh

# L6：调用真实模型的端到端验收（仅在需要验证真实 LLM 链路时运行）
make app-live
```

---

## 3. 线上 / 联调排障 3 步日志串查法

Ello 服务端默认把结构化 JSON 日志写入 `$ELLO_HOME/logs/ello.log`，每条日志都自动带上了 `event_name`、`trace_id`、`request_id`、`session_id`、`run_id`、`bot_id`。排查任何疑难杂症按下面 3 步串查即可定位：

### 第 1 步：先记住最常用的核心 `event_name`

| 阶段 | 关键 `event_name` | 排查用途 |
| :--- | :--- | :--- |
| 请求与鉴权 | `http_request_completed`、`http_domain_error`、`http_unhandled_error` | 快速找 4xx/5xx 请求对应的 `request_id` 与 `trace_id` |
| 并发与调度 | `run_slot_acquired`、`run_slot_released`、`run_harness_stagger_waited` | 查 Run 是否卡在并发闸门或外部 CLI 启动错峰 |
| 会话与分叉 | `session_btw_promoted`、`session_rewind_applied`、`session_restore_applied` | 核对 DAG 头指针切换、Rewind/Restore 与 `btw` 转正 |
| 记忆与评分 | `memory_tidy_completed`、`run_score_recorded` | 查记忆整理耗时、变更数与 Langfuse 评分上报状态 |

### 第 2 步：按 `run_id` / `session_id` / `trace_id` 用 `jq` 串查全链路

```bash
LOG="$ELLO_HOME/logs/ello.log"

# 1) 找出最近 10 条报错日志，拿到它的 trace_id 或 run_id
jq -r 'select(.record.level.name == "ERROR" or .record.level.name == "WARNING")
  | [.record.time.repr, .record.level.name, .record.extra.event_name, .record.extra.trace_id, .record.extra.run_id, .record.message]
  | @tsv' "$LOG" | tail -n 10

# 2) 按 run_id 拉出该次运行的完整时间线
jq -r --arg rid "run_替换为你的ID" 'select(.record.extra.run_id == $rid)
  | [.record.time.repr, .record.level.name, .record.extra.event_name, .record.message]
  | @tsv' "$LOG"

# 3) 按 trace_id 跨 HTTP -> 调度器 -> 子进程回呼全链路串查
jq -r --arg tid "替换为32位trace_id" 'select(.record.extra.trace_id == $tid)
  | [.record.time.repr, .record.extra.event_name, .record.extra.span_id, .record.message]
  | @tsv' "$LOG"
```

### 第 3 步：结合 `/v1/observability/status` 与 Langfuse 深链

如果开启了 `[tracing] exporter = "langfuse"`，直接拿第 2 步查到的 `trace_id` 拼进 `<langfuse_base_url>/trace/<trace_id>` 即可在 Langfuse 查看完整的多 Harness Span 耗时树、首 Token 延迟（`ttft_ms`）与 Token 成本明细；若页面没数据，先调 `GET /v1/observability/status` 确认导出健康状态。
