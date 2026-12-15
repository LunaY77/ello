# Ello Go 后端全量功能对照清单

> 本文档与机器校验文件 [`parity-manifest.json`](./parity-manifest.json) 一一对应，由旧 Python 基线（`origin/dev @ 0267c74cd33f389f7caf13132f263892eb07f998`）与 `docs/openapi.json` 逐条扫描并人工逐项核对生成。
> 所有 Go 业务 Wave 在合入前必须更新 `parity-manifest.json` 对应条目的 `status` 与 `test_refs`，并通过 `server/script/check_parity.sh` 机械门禁。

## 总览统计

| 类别 | 条目数 | 说明 |
| :--- | ---: | :--- |
| 公开 HTTP 操作（`http_public`） | 199 | 对照 `docs/openapi.json` 全部 `METHOD /path`，零遗漏 |
| 内部 Agent Bridge 路由（`http_internal`） | 36 | `/internal/v1/*` 本机桥接路由，严禁进入公开 OpenAPI |
| SQLite 数据表（`db_table`） | 43 | 全部 43 张现网表到干净 `00001_init.sql` 的精确映射 |
| Global SSE 实时事件（`realtime_global_sse`） | 36 | `GET /v1/events/stream` 28 类实体变更 + 6 类领域事件 + 重同步 + 心跳 |
| Session SSE 实时事件（`realtime_session_sse`） | 21 | `GET /v1/sessions/{session_id}/stream` 19 类事件 + 重同步 + 心跳 |
| WebSocket 帧与 JSON-RPC 方法（`realtime_ws`） | 17 | 交互终端 WS 帧 + HostBridge 双向 JSON-RPC 2.0 方法 |
| CLI 与三二进制命令（`cli_command`） | 52 | `ello` / `ello-server` / `ello-node` 精确归属划分 |
| 业务与领域错误码（`error_code`） | 96 | 统一错误信封稳定错误码与 HTTP 状态码映射 |
| 安全护栏与跨平台防线（`security_guardrail`） | 15 | 含 Windows 路径/Junction/ADS、脱敏、Ed25519、4 级权限、4 级租约与 PR #165 的 7 项 HostBridge 教训 |
| **合计** | **515** | **全量零省略逐项核对基准** |

### 按 Wave 分布

| Wave | 条目数 | 涵盖范围 |
| :--- | ---: | :--- |
| `M1-A` | 87 | **87 / 87（100% `parity-verified`）**：M1-A1~A4 真库接线、CLI、黑盒 Golden 与 87 条对照项全部闭环 |
| `M1-B` | 258 | **258 / 258（100% `parity-verified`）**：M1-B1~B4 全部 153 公开 + 21 内部路由、实时通道、错误码与安全防线闭环（M1 合计 345 / 345） |
| `M2-A` | 19 | 按总执行计划认领并在合入前完成 `parity-verified` 闭环 |
| `M2-B` | 151 | 按总执行计划认领并在合入前完成 `parity-verified` 闭环 |

## 1. 公开 HTTP 操作（199 条，逐 `METHOD /path` 编号）

| ID | Wave | Method | Path | Tag | 旧 Python 源码 | 状态 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `HTTP-001` | `M1-A` | `POST` | `/v1/auth/stream-ticket` | `bootstrap` | `python/packages/ello/src/ello/api/v1/bootstrap.py` | `parity-verified` |
| `HTTP-002` | `M1-A` | `GET` | `/v1/bootstrap` | `bootstrap` | `python/packages/ello/src/ello/api/v1/bootstrap.py` | `parity-verified` |
| `HTTP-003` | `M1-B` | `GET` | `/v1/bot-folders` | `bot-folders` | `python/packages/ello/src/ello/api/v1/bot_folders.py` | `pending` |
| `HTTP-004` | `M1-B` | `POST` | `/v1/bot-folders` | `bot-folders` | `python/packages/ello/src/ello/api/v1/bot_folders.py` | `pending` |
| `HTTP-005` | `M1-B` | `DELETE` | `/v1/bot-folders/{folder_id}` | `bot-folders` | `python/packages/ello/src/ello/api/v1/bot_folders.py` | `pending` |
| `HTTP-006` | `M1-B` | `PATCH` | `/v1/bot-folders/{folder_id}` | `bot-folders` | `python/packages/ello/src/ello/api/v1/bot_folders.py` | `pending` |
| `HTTP-007` | `M1-B` | `POST` | `/v1/bot-folders/{folder_id}/mark-read` | `bot-folders` | `python/packages/ello/src/ello/api/v1/bot_folders.py` | `pending` |
| `HTTP-008` | `M1-B` | `POST` | `/v1/bot-folders/reorder` | `bot-folders` | `python/packages/ello/src/ello/api/v1/bot_folders.py` | `pending` |
| `HTTP-009` | `M1-B` | `GET` | `/v1/bots` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-010` | `M1-B` | `POST` | `/v1/bots` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-011` | `M1-B` | `DELETE` | `/v1/bots/{bot_id}` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-012` | `M1-B` | `GET` | `/v1/bots/{bot_id}` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-013` | `M1-B` | `PATCH` | `/v1/bots/{bot_id}` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-014` | `M1-B` | `POST` | `/v1/bots/{bot_id}/home-session/reset` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-015` | `M1-B` | `GET` | `/v1/bots/{bot_id}/memory` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-016` | `M1-B` | `DELETE` | `/v1/bots/{bot_id}/memory/{topic}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-017` | `M1-B` | `GET` | `/v1/bots/{bot_id}/memory/{topic}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-018` | `M1-B` | `PUT` | `/v1/bots/{bot_id}/memory/{topic}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-019` | `M1-B` | `POST` | `/v1/bots/{bot_id}/memory/tidy` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-020` | `M1-B` | `GET` | `/v1/bots/{bot_id}/memory/tidy-runs` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-021` | `M1-B` | `GET` | `/v1/bots/{bot_id}/memory/tidy-runs/{run_id}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-022` | `M1-B` | `POST` | `/v1/bots/{bot_id}/memory/tidy-runs/{run_id}/undo` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-023` | `M1-B` | `POST` | `/v1/bots/{bot_id}/mute` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-024` | `M1-B` | `POST` | `/v1/bots/{bot_id}/pause` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-025` | `M1-B` | `GET` | `/v1/bots/{bot_id}/projects` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-026` | `M1-B` | `DELETE` | `/v1/bots/{bot_id}/projects/{project_id}` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-027` | `M1-B` | `PUT` | `/v1/bots/{bot_id}/projects/{project_id}` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-028` | `M1-B` | `POST` | `/v1/bots/{bot_id}/resume` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-029` | `M1-B` | `GET` | `/v1/bots/{bot_id}/soul` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-030` | `M1-B` | `PUT` | `/v1/bots/{bot_id}/soul` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-031` | `M1-B` | `POST` | `/v1/bots/{bot_id}/unmute` | `bots` | `python/packages/ello/src/ello/api/v1/bots.py` | `pending` |
| `HTTP-032` | `M2-B` | `GET` | `/v1/browser/profiles` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-033` | `M2-B` | `POST` | `/v1/browser/profiles` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-034` | `M2-B` | `DELETE` | `/v1/browser/profiles/{profile_id}` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-035` | `M2-B` | `GET` | `/v1/browser/profiles/{profile_id}` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-036` | `M2-B` | `GET` | `/v1/browser/tabs` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-037` | `M2-B` | `POST` | `/v1/browser/tabs` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-038` | `M2-B` | `DELETE` | `/v1/browser/tabs/{browser_tab_id}` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-039` | `M2-B` | `GET` | `/v1/browser/tabs/{browser_tab_id}` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-040` | `M2-B` | `PATCH` | `/v1/browser/tabs/{browser_tab_id}` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-041` | `M2-B` | `POST` | `/v1/browser/tabs/{browser_tab_id}/action` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-042` | `M2-B` | `POST` | `/v1/browser/tabs/{browser_tab_id}/batch` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-043` | `M2-B` | `POST` | `/v1/browser/tabs/{browser_tab_id}/handoff/resume` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-044` | `M2-B` | `POST` | `/v1/browser/tabs/{browser_tab_id}/handoff/takeover` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-045` | `M2-B` | `GET` | `/v1/browser/tabs/{browser_tab_id}/snapshot` | `browser` | `python/packages/ello/src/ello/api/v1/browser.py` | `pending` |
| `HTTP-046` | `M1-B` | `GET` | `/v1/code-comments` | `code-comments` | `python/packages/ello/src/ello/api/v1/comments.py` | `pending` |
| `HTTP-047` | `M1-B` | `POST` | `/v1/code-comments` | `code-comments` | `python/packages/ello/src/ello/api/v1/comments.py` | `pending` |
| `HTTP-048` | `M1-B` | `DELETE` | `/v1/code-comments/{comment_id}` | `code-comments` | `python/packages/ello/src/ello/api/v1/comments.py` | `pending` |
| `HTTP-049` | `M1-B` | `GET` | `/v1/code-comments/{comment_id}` | `code-comments` | `python/packages/ello/src/ello/api/v1/comments.py` | `pending` |
| `HTTP-050` | `M1-B` | `PATCH` | `/v1/code-comments/{comment_id}` | `code-comments` | `python/packages/ello/src/ello/api/v1/comments.py` | `pending` |
| `HTTP-051` | `M1-B` | `POST` | `/v1/code-comments/batch-send` | `code-comments` | `python/packages/ello/src/ello/api/v1/comments.py` | `pending` |
| `HTTP-052` | `M2-B` | `GET` | `/v1/connectors` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-053` | `M2-B` | `POST` | `/v1/connectors` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-054` | `M2-B` | `DELETE` | `/v1/connectors/{cid}` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-055` | `M2-B` | `GET` | `/v1/connectors/{cid}` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-056` | `M2-B` | `PATCH` | `/v1/connectors/{cid}` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-057` | `M2-B` | `GET` | `/v1/connectors/{cid}/bot-acl` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-058` | `M2-B` | `POST` | `/v1/connectors/{cid}/bot-acl` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-059` | `M2-B` | `DELETE` | `/v1/connectors/{cid}/bot-acl/{bot_id}` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-060` | `M2-B` | `PUT` | `/v1/connectors/{cid}/bot-acl/{bot_id}` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-061` | `M2-B` | `GET` | `/v1/connectors/{cid}/github/status` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-062` | `M2-B` | `POST` | `/v1/connectors/{cid}/probe` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-063` | `M2-B` | `POST` | `/v1/connectors/{cid}/reconnect` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-064` | `M2-B` | `POST` | `/v1/connectors/{cid}/start` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-065` | `M2-B` | `POST` | `/v1/connectors/{cid}/stop` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-066` | `M2-B` | `POST` | `/v1/connectors/{cid}/webhooks/github` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-067` | `M2-B` | `GET` | `/v1/connectors/{cid}/whitelist` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-068` | `M2-B` | `POST` | `/v1/connectors/{cid}/whitelist` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-069` | `M2-B` | `DELETE` | `/v1/connectors/{cid}/whitelist/{peer_id}` | `connectors` | `python/packages/ello/src/ello/api/v1/connectors.py` | `pending` |
| `HTTP-070` | `M1-A` | `GET` | `/v1/devices` | `devices` | `python/packages/ello/src/ello/api/v1/devices.py` | `parity-verified` |
| `HTTP-071` | `M1-A` | `DELETE` | `/v1/devices/{device_id}` | `devices` | `python/packages/ello/src/ello/api/v1/devices.py` | `parity-verified` |
| `HTTP-072` | `M1-A` | `PATCH` | `/v1/devices/{device_id}` | `devices` | `python/packages/ello/src/ello/api/v1/devices.py` | `parity-verified` |
| `HTTP-073` | `M1-A` | `GET` | `/v1/events/changes` | `events` | `python/packages/ello/src/ello/api/v1/events.py` | `parity-verified` |
| `HTTP-074` | `M1-A` | `GET` | `/v1/events/stream` | `events` | `python/packages/ello/src/ello/api/v1/events.py` | `parity-verified` |
| `HTTP-075` | `M1-B` | `GET` | `/v1/fs/dirs` | `fs` | `python/packages/ello/src/ello/api/v1/fs.py` | `pending` |
| `HTTP-076` | `M1-B` | `GET` | `/v1/harnesses` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-077` | `M1-B` | `POST` | `/v1/harnesses/agy/auth/cancel` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-078` | `M1-B` | `POST` | `/v1/harnesses/agy/auth/complete` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-079` | `M1-B` | `POST` | `/v1/harnesses/agy/auth/login` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-080` | `M1-B` | `GET` | `/v1/harnesses/agy/auth/status` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-081` | `M1-B` | `POST` | `/v1/harnesses/agy/circuit-breaker/reset` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-082` | `M1-B` | `GET` | `/v1/harnesses/agy/quota` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-083` | `M1-B` | `POST` | `/v1/harnesses/agy/quota/refresh` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-084` | `M1-B` | `POST` | `/v1/harnesses/probe` | `harnesses` | `python/packages/ello/src/ello/api/v1/harnesses.py` | `pending` |
| `HTTP-085` | `M1-A` | `GET` | `/v1/health` | `bootstrap` | `python/packages/ello/src/ello/api/v1/bootstrap.py` | `parity-verified` |
| `HTTP-086` | `M2-A` | `GET` | `/v1/hosts` | `browser` | `python/packages/ello/src/ello/api/v1/browser_ws.py` | `pending` |
| `HTTP-087` | `M1-B` | `GET` | `/v1/inbox` | `inbox` | `python/packages/ello/src/ello/api/v1/inbox.py` | `pending` |
| `HTTP-088` | `M1-B` | `GET` | `/v1/inbox/{item_id}` | `inbox` | `python/packages/ello/src/ello/api/v1/inbox.py` | `pending` |
| `HTTP-089` | `M1-B` | `POST` | `/v1/inbox/{item_id}/resolve` | `inbox` | `python/packages/ello/src/ello/api/v1/inbox.py` | `pending` |
| `HTTP-090` | `M1-B` | `GET` | `/v1/items` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-091` | `M1-B` | `POST` | `/v1/items` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-092` | `M1-B` | `DELETE` | `/v1/items/{item_id}` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-093` | `M1-B` | `GET` | `/v1/items/{item_id}` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-094` | `M1-B` | `PATCH` | `/v1/items/{item_id}` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-095` | `M1-B` | `GET` | `/v1/items/{item_id}/comments` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-096` | `M1-B` | `POST` | `/v1/items/{item_id}/comments` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-097` | `M1-B` | `POST` | `/v1/items/{item_id}/dependencies` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-098` | `M1-B` | `DELETE` | `/v1/items/{item_id}/dependencies/{depends_on_item_id}` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-099` | `M1-B` | `POST` | `/v1/items/{item_id}/links` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-100` | `M1-B` | `DELETE` | `/v1/items/{item_id}/links/{link_id}` | `items` | `python/packages/ello/src/ello/api/v1/items.py` | `pending` |
| `HTTP-101` | `M2-B` | `GET` | `/v1/observability/status` | `observability` | `python/packages/ello/src/ello/api/v1/observability.py` | `pending` |
| `HTTP-102` | `M1-A` | `POST` | `/v1/pairing/codes` | `pairing` | `python/packages/ello/src/ello/api/v1/pairing.py` | `parity-verified` |
| `HTTP-103` | `M1-A` | `DELETE` | `/v1/pairing/codes/{pair_id}` | `pairing` | `python/packages/ello/src/ello/api/v1/pairing.py` | `parity-verified` |
| `HTTP-104` | `M1-A` | `POST` | `/v1/pairing/exchange` | `pairing` | `python/packages/ello/src/ello/api/v1/pairing.py` | `parity-verified` |
| `HTTP-105` | `M1-B` | `GET` | `/v1/projects` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-106` | `M1-B` | `POST` | `/v1/projects` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-107` | `M1-B` | `DELETE` | `/v1/projects/{pid}` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-108` | `M1-B` | `GET` | `/v1/projects/{pid}` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-109` | `M1-B` | `PATCH` | `/v1/projects/{pid}` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-110` | `M1-B` | `GET` | `/v1/projects/{pid}/repos` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-111` | `M1-B` | `POST` | `/v1/projects/{pid}/repos/rescan` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-112` | `M1-B` | `GET` | `/v1/projects/{pid}/worktrees` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py`, `python/packages/ello/src/ello/api/v1/project_worktrees.py` | `pending` |
| `HTTP-113` | `M1-B` | `POST` | `/v1/projects/{pid}/worktrees` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py`, `python/packages/ello/src/ello/api/v1/project_worktrees.py` | `pending` |
| `HTTP-114` | `M1-B` | `GET` | `/v1/projects/{pid}/worktrees/git` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py`, `python/packages/ello/src/ello/api/v1/project_worktrees.py` | `pending` |
| `HTTP-115` | `M1-B` | `POST` | `/v1/projects/{pid}/worktrees/prune` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py`, `python/packages/ello/src/ello/api/v1/project_worktrees.py` | `pending` |
| `HTTP-116` | `M1-B` | `GET` | `/v1/projects/{project_id}/memory` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-117` | `M1-B` | `DELETE` | `/v1/projects/{project_id}/memory/{topic}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-118` | `M1-B` | `GET` | `/v1/projects/{project_id}/memory/{topic}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-119` | `M1-B` | `PUT` | `/v1/projects/{project_id}/memory/{topic}` | `memory` | `python/packages/ello/src/ello/api/v1/memory.py` | `pending` |
| `HTTP-120` | `M1-B` | `POST` | `/v1/projects/clone` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-121` | `M1-B` | `GET` | `/v1/projects/clone/{job_id}` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-122` | `M1-B` | `POST` | `/v1/projects/init` | `projects` | `python/packages/ello/src/ello/api/v1/projects.py` | `pending` |
| `HTTP-123` | `M2-B` | `POST` | `/v1/runs/{run_id}/score` | `observability` | `python/packages/ello/src/ello/api/v1/observability.py` | `pending` |
| `HTTP-124` | `M1-B` | `GET` | `/v1/sessions` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-125` | `M1-B` | `POST` | `/v1/sessions` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-126` | `M1-B` | `DELETE` | `/v1/sessions/{sid}` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-127` | `M1-B` | `GET` | `/v1/sessions/{sid}` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-128` | `M1-B` | `PATCH` | `/v1/sessions/{sid}` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-129` | `M1-B` | `POST` | `/v1/sessions/{sid}/bot-offers/{offer_id}` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-130` | `M1-B` | `GET` | `/v1/sessions/{sid}/branches` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-131` | `M1-B` | `POST` | `/v1/sessions/{sid}/cancel` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-132` | `M1-B` | `POST` | `/v1/sessions/{sid}/compact` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-133` | `M1-B` | `POST` | `/v1/sessions/{sid}/fork` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-134` | `M1-B` | `POST` | `/v1/sessions/{sid}/handover` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-135` | `M1-B` | `POST` | `/v1/sessions/{sid}/messages` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-136` | `M1-B` | `POST` | `/v1/sessions/{sid}/promote` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-137` | `M1-B` | `GET` | `/v1/sessions/{sid}/queue` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-138` | `M1-B` | `DELETE` | `/v1/sessions/{sid}/queue/{qid}` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-139` | `M1-B` | `PATCH` | `/v1/sessions/{sid}/queue/{qid}` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-140` | `M1-B` | `POST` | `/v1/sessions/{sid}/queue/{qid}/promote` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-141` | `M1-B` | `GET` | `/v1/sessions/{sid}/records` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-142` | `M1-B` | `POST` | `/v1/sessions/{sid}/restore` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-143` | `M1-B` | `POST` | `/v1/sessions/{sid}/resume` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-144` | `M1-B` | `POST` | `/v1/sessions/{sid}/rewind` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-145` | `M1-B` | `POST` | `/v1/sessions/{sid}/side-chats/{side_id}/merge` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-146` | `M1-B` | `POST` | `/v1/sessions/{sid}/stop` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-147` | `M1-B` | `GET` | `/v1/sessions/{sid}/stream` | `sessions` | `python/packages/ello/src/ello/api/v1/sessions.py` | `pending` |
| `HTTP-148` | `M1-B` | `GET` | `/v1/sessions/{sid}/visuals/{filename}` | `workbench` | `python/packages/ello/src/ello/api/v1/workbench.py` | `pending` |
| `HTTP-149` | `M1-B` | `GET` | `/v1/sessions/{sid}/visuals/image` | `workbench` | `python/packages/ello/src/ello/api/v1/workbench.py` | `pending` |
| `HTTP-150` | `M1-A` | `GET` | `/v1/settings` | `settings` | `python/packages/ello/src/ello/api/v1/settings.py` | `parity-verified` |
| `HTTP-151` | `M1-A` | `PATCH` | `/v1/settings` | `settings` | `python/packages/ello/src/ello/api/v1/settings.py` | `parity-verified` |
| `HTTP-152` | `M2-A` | `GET` | `/v1/skills` | `skills` | `python/packages/ello/src/ello/api/v1/skills.py` | `pending` |
| `HTTP-153` | `M2-B` | `GET` | `/v1/swarms/{swarm_id}/messages` | `swarm` | `python/packages/ello/src/ello/api/v1/swarm.py` | `pending` |
| `HTTP-154` | `M2-B` | `GET` | `/v1/swarms/{swarm_id}/tasks` | `swarm` | `python/packages/ello/src/ello/api/v1/swarm.py` | `pending` |
| `HTTP-155` | `M1-B` | `DELETE` | `/v1/terminals/{tid}` | `terminals` | `python/packages/ello/src/ello/api/v1/terminals.py` | `pending` |
| `HTTP-156` | `M1-B` | `POST` | `/v1/terminals/{tid}/resize` | `terminals` | `python/packages/ello/src/ello/api/v1/terminals.py` | `pending` |
| `HTTP-157` | `M1-B` | `POST` | `/v1/terminals/{tid}/signal` | `terminals` | `python/packages/ello/src/ello/api/v1/terminals.py` | `pending` |
| `HTTP-158` | `M1-B` | `GET` | `/v1/usage` | `usage` | `python/packages/ello/src/ello/api/v1/usage.py` | `pending` |
| `HTTP-159` | `M1-B` | `POST` | `/v1/workbench/ack` | `workbench` | `python/packages/ello/src/ello/api/v1/workbench.py` | `pending` |
| `HTTP-160` | `M2-B` | `GET` | `/v1/workflows` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-161` | `M2-B` | `POST` | `/v1/workflows` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-162` | `M2-B` | `DELETE` | `/v1/workflows/{wf_id}` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-163` | `M2-B` | `GET` | `/v1/workflows/{wf_id}` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-164` | `M2-B` | `PATCH` | `/v1/workflows/{wf_id}` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-165` | `M2-B` | `POST` | `/v1/workflows/{wf_id}/run` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-166` | `M2-B` | `GET` | `/v1/workflows/{wf_id}/runs` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-167` | `M2-B` | `POST` | `/v1/workflows/events/{event_name}` | `workflows` | `python/packages/ello/src/ello/api/v1/workflows.py` | `pending` |
| `HTTP-168` | `M1-B` | `DELETE` | `/v1/worktrees/{wid}` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-169` | `M1-B` | `GET` | `/v1/worktrees/{wid}` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-170` | `M1-B` | `PATCH` | `/v1/worktrees/{wid}` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-171` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/checkpoints` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-172` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/commit` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-173` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/commit-message` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-174` | `M1-B` | `GET` | `/v1/worktrees/{wid}/git/diff` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-175` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/discard` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-176` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/hunks/discard` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-177` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/hunks/stage` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-178` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/hunks/unstage` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-179` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/merge` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-180` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/push` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-181` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/restore` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-182` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/stage` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-183` | `M1-B` | `GET` | `/v1/worktrees/{wid}/git/status` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-184` | `M1-B` | `POST` | `/v1/worktrees/{wid}/git/unstage` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-185` | `M1-B` | `POST` | `/v1/worktrees/{wid}/handover` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-186` | `M1-B` | `GET` | `/v1/worktrees/{wid}/ports` | `terminals` | `python/packages/ello/src/ello/api/v1/terminals.py` | `pending` |
| `HTTP-187` | `M1-B` | `GET` | `/v1/worktrees/{wid}/prs` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-188` | `M1-B` | `POST` | `/v1/worktrees/{wid}/sleep` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-189` | `M1-B` | `GET` | `/v1/worktrees/{wid}/terminals` | `terminals` | `python/packages/ello/src/ello/api/v1/terminals.py` | `pending` |
| `HTTP-190` | `M1-B` | `POST` | `/v1/worktrees/{wid}/terminals` | `terminals` | `python/packages/ello/src/ello/api/v1/terminals.py` | `pending` |
| `HTTP-191` | `M1-B` | `POST` | `/v1/worktrees/{wid}/wake` | `worktrees` | `python/packages/ello/src/ello/api/v1/worktrees.py` | `pending` |
| `HTTP-192` | `M1-B` | `POST` | `/v1/worktrees/{worktree_id}/dirs` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-193` | `M1-B` | `DELETE` | `/v1/worktrees/{worktree_id}/files` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-194` | `M1-B` | `POST` | `/v1/worktrees/{worktree_id}/files` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-195` | `M1-B` | `GET` | `/v1/worktrees/{worktree_id}/files/content` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-196` | `M1-B` | `PUT` | `/v1/worktrees/{worktree_id}/files/content` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-197` | `M1-B` | `POST` | `/v1/worktrees/{worktree_id}/files/rename` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-198` | `M1-B` | `GET` | `/v1/worktrees/{worktree_id}/search` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |
| `HTTP-199` | `M1-B` | `GET` | `/v1/worktrees/{worktree_id}/tree` | `workspace-files` | `python/packages/ello/src/ello/api/v1/workspace_files.py` | `pending` |

## 2. 内部 Agent Bridge 路由（36 条，严禁暴露至公开 OpenAPI）

| ID | Wave | Method | Path | 旧 Python 源码 | 状态 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `INTERNAL-001` | `M1-B` | `POST` | `/internal/v1/ask` | `python/packages/ello/src/ello/api/internal/bridge_routes.py` | `pending` |
| `INTERNAL-002` | `M1-B` | `POST` | `/internal/v1/bots/offer` | `python/packages/ello/src/ello/api/internal/bot_offer_routes.py` | `pending` |
| `INTERNAL-003` | `M2-B` | `POST` | `/internal/v1/browser/{action}` | `python/packages/ello/src/ello/api/internal/browser_routes.py` | `pending` |
| `INTERNAL-004` | `M2-B` | `GET` | `/internal/v1/github/pr` | `python/packages/ello/src/ello/api/internal/github_routes.py` | `pending` |
| `INTERNAL-005` | `M2-B` | `GET` | `/internal/v1/github/status` | `python/packages/ello/src/ello/api/internal/github_routes.py` | `pending` |
| `INTERNAL-006` | `M2-B` | `POST` | `/internal/v1/github/watch-pr` | `python/packages/ello/src/ello/api/internal/github_routes.py` | `pending` |
| `INTERNAL-007` | `M2-B` | `DELETE` | `/internal/v1/github/watch-pr/{wait_id}` | `python/packages/ello/src/ello/api/internal/github_routes.py` | `pending` |
| `INTERNAL-008` | `M1-B` | `GET` | `/internal/v1/items` | `python/packages/ello/src/ello/api/internal/items_routes.py` | `pending` |
| `INTERNAL-009` | `M1-B` | `POST` | `/internal/v1/items` | `python/packages/ello/src/ello/api/internal/items_routes.py` | `pending` |
| `INTERNAL-010` | `M1-B` | `GET` | `/internal/v1/items/{item_id}` | `python/packages/ello/src/ello/api/internal/items_routes.py` | `pending` |
| `INTERNAL-011` | `M1-B` | `PATCH` | `/internal/v1/items/{item_id}` | `python/packages/ello/src/ello/api/internal/items_routes.py` | `pending` |
| `INTERNAL-012` | `M1-B` | `POST` | `/internal/v1/items/{item_id}/comments` | `python/packages/ello/src/ello/api/internal/items_routes.py` | `pending` |
| `INTERNAL-013` | `M1-B` | `POST` | `/internal/v1/items/{item_id}/links` | `python/packages/ello/src/ello/api/internal/items_routes.py` | `pending` |
| `INTERNAL-014` | `M2-B` | `POST` | `/internal/v1/mail/ask` | `python/packages/ello/src/ello/api/internal/mail_routes.py` | `pending` |
| `INTERNAL-015` | `M2-B` | `POST` | `/internal/v1/mail/inbox` | `python/packages/ello/src/ello/api/internal/mail_routes.py` | `pending` |
| `INTERNAL-016` | `M2-B` | `POST` | `/internal/v1/mail/reply` | `python/packages/ello/src/ello/api/internal/mail_routes.py` | `pending` |
| `INTERNAL-017` | `M2-B` | `POST` | `/internal/v1/mail/send` | `python/packages/ello/src/ello/api/internal/mail_routes.py` | `pending` |
| `INTERNAL-018` | `M1-B` | `POST` | `/internal/v1/memory/read` | `python/packages/ello/src/ello/api/internal/bridge_routes.py` | `pending` |
| `INTERNAL-019` | `M1-B` | `POST` | `/internal/v1/memory/search` | `python/packages/ello/src/ello/api/internal/bridge_routes.py` | `pending` |
| `INTERNAL-020` | `M1-B` | `POST` | `/internal/v1/memory/write` | `python/packages/ello/src/ello/api/internal/bridge_routes.py` | `pending` |
| `INTERNAL-021` | `M2-B` | `POST` | `/internal/v1/swarm/complete` | `python/packages/ello/src/ello/api/internal/swarm_routes.py` | `pending` |
| `INTERNAL-022` | `M2-B` | `POST` | `/internal/v1/swarm/reassign` | `python/packages/ello/src/ello/api/internal/swarm_routes.py` | `pending` |
| `INTERNAL-023` | `M2-B` | `POST` | `/internal/v1/swarm/review` | `python/packages/ello/src/ello/api/internal/swarm_routes.py` | `pending` |
| `INTERNAL-024` | `M2-B` | `POST` | `/internal/v1/swarm/spawn` | `python/packages/ello/src/ello/api/internal/swarm_routes.py` | `pending` |
| `INTERNAL-025` | `M2-B` | `POST` | `/internal/v1/swarm/status` | `python/packages/ello/src/ello/api/internal/swarm_routes.py` | `pending` |
| `INTERNAL-026` | `M2-B` | `POST` | `/internal/v1/swarm/submit` | `python/packages/ello/src/ello/api/internal/swarm_routes.py` | `pending` |
| `INTERNAL-027` | `M1-B` | `POST` | `/internal/v1/workbench/browser/open` | `python/packages/ello/src/ello/api/internal/workbench_routes.py` | `pending` |
| `INTERNAL-028` | `M1-B` | `POST` | `/internal/v1/workbench/cleanup` | `python/packages/ello/src/ello/api/internal/workbench_routes.py` | `pending` |
| `INTERNAL-029` | `M1-B` | `POST` | `/internal/v1/workbench/file/open` | `python/packages/ello/src/ello/api/internal/workbench_routes.py` | `pending` |
| `INTERNAL-030` | `M1-B` | `GET` | `/internal/v1/workbench/list` | `python/packages/ello/src/ello/api/internal/workbench_routes.py` | `pending` |
| `INTERNAL-031` | `M1-B` | `POST` | `/internal/v1/workbench/stage` | `python/packages/ello/src/ello/api/internal/workbench_routes.py` | `pending` |
| `INTERNAL-032` | `M1-B` | `POST` | `/internal/v1/workbench/terminal/run` | `python/packages/ello/src/ello/api/internal/workbench_routes.py` | `pending` |
| `INTERNAL-033` | `M1-B` | `GET` | `/internal/v1/worktree` | `python/packages/ello/src/ello/api/internal/worktree_routes.py` | `pending` |
| `INTERNAL-034` | `M1-B` | `POST` | `/internal/v1/worktree/create` | `python/packages/ello/src/ello/api/internal/worktree_routes.py` | `pending` |
| `INTERNAL-035` | `M1-B` | `POST` | `/internal/v1/worktree/handover` | `python/packages/ello/src/ello/api/internal/worktree_routes.py` | `pending` |
| `INTERNAL-036` | `M1-B` | `POST` | `/internal/v1/worktree/release` | `python/packages/ello/src/ello/api/internal/worktree_routes.py` | `pending` |

## 3. SQLite 数据表映射（43 张表 -> 干净 `00001_init.sql`）

| ID | Wave | 旧表名 | 映射目标表 | 处置 | 依据与说明 | 旧模型文件 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `DB-001` | `M1-A` | `app_settings` | `app_settings` | `keep` | 核心控制面全局配置键值表，直接落入 00001_init.sql。 | `python/packages/ello/src/ello/models/system.py` |
| `DB-002` | `M1-A` | `bot_folders` | `bot_folders` | `keep` | Bot 分组目录树结构，直接保留于 00001_init.sql。 | `python/packages/ello/src/ello/models/bot_folder.py` |
| `DB-003` | `M1-A` | `bot_messages` | `bot_messages` | `keep` | Swarm 多 Bot 邮箱消息持久化表，M1-A 建表、M2-B 业务接入。 | `python/packages/ello/src/ello/models/swarm.py` |
| `DB-004` | `M1-A` | `bot_projects` | `bot_projects` | `keep` | Bot 与 Project 多对多绑定关系表，直接保留。 | `python/packages/ello/src/ello/models/bot.py` |
| `DB-005` | `M1-A` | `bots` | `bots` | `keep` | Bot 核心实体表（单一命名/目录/配置/乐观锁），直接保留。 | `python/packages/ello/src/ello/models/bot.py` |
| `DB-006` | `M1-A` | `browser_profiles` | `browser_profiles` | `keep` | 受控浏览器 Profile 配置表，M1-A 建表、M2-B 业务接入。 | `python/packages/ello/src/ello/models/browser.py` |
| `DB-007` | `M1-A` | `browser_tabs` | `browser_tabs` | `keep` | 受控浏览器标签页状态与控制权纪元表（强制 browser_tab_id），直接保留。 | `python/packages/ello/src/ello/models/browser.py` |
| `DB-008` | `M1-A` | `change_events` | `change_events` | `keep` | 全局增量事件 Outbox 表，与 WriteTx 原子提交以支撑 Last-Event-ID 重放。 | `python/packages/ello/src/ello/models/system.py` |
| `DB-009` | `M1-A` | `code_comments` | `code_comments` | `keep` | 行内代码评审批注持久化表，直接保留。 | `python/packages/ello/src/ello/models/workspace.py` |
| `DB-010` | `M1-A` | `connector_bot_acl` | `connector_bot_acl` | `keep` | 外部连接器与 Bot 访问控制列表，直接保留。 | `python/packages/ello/src/ello/models/connector.py` |
| `DB-011` | `M1-A` | `connector_routes` | `connector_routes` | `keep` | 外部连接器会话路由绑定表，直接保留。 | `python/packages/ello/src/ello/models/connector.py` |
| `DB-012` | `M1-A` | `connector_whitelist` | `connector_whitelist` | `keep` | 外部连接器发件人/群组白名单，直接保留。 | `python/packages/ello/src/ello/models/connector.py` |
| `DB-013` | `M1-A` | `connectors` | `connectors` | `keep` | 外部连接器（飞书/GitHub 等）配置与状态表，直接保留。 | `python/packages/ello/src/ello/models/connector.py` |
| `DB-014` | `M1-A` | `github_object_snapshots` | `github_object_snapshots` | `keep` | GitHub ETag 304 缓存与 PR/Issue 状态快照表，直接保留。 | `python/packages/ello/src/ello/models/github.py` |
| `DB-015` | `M1-A` | `idempotency_keys` | `idempotency_keys` | `keep` | 写接口 Idempotency-Key 幂等去重与请求体哈希校验表，直接保留。 | `python/packages/ello/src/ello/models/system.py` |
| `DB-016` | `M1-A` | `inbox_items` | `inbox_items` | `keep` | 7 类人类审批与交互卡片表（含载荷哈希防篡改），直接保留。 | `python/packages/ello/src/ello/models/inbox.py` |
| `DB-017` | `M1-A` | `item_dependencies` | `item_dependencies` | `keep` | WorkItem 阻塞依赖有向无环图边表，直接保留。 | `python/packages/ello/src/ello/models/work_item.py` |
| `DB-018` | `M1-A` | `mailbox_deliveries` | `mailbox_deliveries` | `keep` | Swarm 邮箱投递回执与重试状态表，直接保留。 | `python/packages/ello/src/ello/models/swarm.py` |
| `DB-019` | `M1-A` | `memory_tidy_runs` | `memory_tidy_runs` | `keep` | 记忆整理任务与快照回滚审计记录表，直接保留。 | `python/packages/ello/src/ello/models/bot.py` |
| `DB-020` | `M1-A` | `once_waits` | `once_waits` | `keep` | 一次性事件等待（--once / watch-pr）持久化表，直接保留。 | `python/packages/ello/src/ello/models/workflow.py` |
| `DB-021` | `M1-A` | `outbox_items` | `outbox_items` | `keep` | 外部连接器出站消息可靠投递 Outbox 表，直接保留。 | `python/packages/ello/src/ello/models/connector.py` |
| `DB-022` | `M1-A` | `page_annotations` | `page_annotations` | `keep` | 设计批注与浏览器页面锚点草稿表，直接保留。 | `python/packages/ello/src/ello/models/browser.py` |
| `DB-023` | `M1-A` | `paired_devices` | `paired_devices` | `keep` | RFC-3A 已配对设备与可吊销设备 Token 哈希表，直接保留。 | `python/packages/ello/src/ello/models/device.py` |
| `DB-024` | `M1-A` | `pairing_sessions` | `pairing_sessions` | `keep` | RFC-3A 一次性配对码与 Ed25519 挑战会话表，直接保留。 | `python/packages/ello/src/ello/models/device.py` |
| `DB-025` | `M1-A` | `projects` | `projects` | `keep` | 托管本地代码仓项目表，直接保留。 | `python/packages/ello/src/ello/models/workspace.py` |
| `DB-026` | `M1-A` | `retired_worktree_names` | `retired_worktree_names` | `keep` | 已退役 Worktree 名称防复用墓碑表，直接保留。 | `python/packages/ello/src/ello/models/workspace.py` |
| `DB-027` | `M1-A` | `run_queue_items` | `run_queue_items` | `keep` | 单会话串行 Run 排队槽位表，直接保留。 | `python/packages/ello/src/ello/models/session.py` |
| `DB-028` | `M1-A` | `runs` | `runs` | `keep` | Agent Run 执行状态、Token 用量与错误记录表，直接保留。 | `python/packages/ello/src/ello/models/session.py` |
| `DB-029` | `M1-A` | `session_harness_threads` | `session_harness_threads` | `keep` | Session 与外部 Harness（Claude/Codex/AGY）线程映射表，直接保留。 | `python/packages/ello/src/ello/models/session.py` |
| `DB-030` | `M1-A` | `session_nodes` | `session_nodes` | `keep` | Session DAG 消息节点索引表（配合 JSONL v4 ReadAt 随机读），直接保留。 | `python/packages/ello/src/ello/models/session.py` |
| `DB-031` | `M1-A` | `session_rewinds` | `session_rewinds` | `keep` | 会话时间旅行回退（Rewind）审计表，直接保留。 | `python/packages/ello/src/ello/models/session.py` |
| `DB-032` | `M1-A` | `sessions` | `sessions` | `keep` | 核心会话表（主会话/Side Chat/Fork/乐观锁），直接保留。 | `python/packages/ello/src/ello/models/session.py` |
| `DB-033` | `M1-A` | `swarm_dispatches` | `swarm_dispatches` | `keep` | Swarm 派发尝试与 Fencing 纪元表，直接保留。 | `python/packages/ello/src/ello/models/swarm.py` |
| `DB-034` | `M1-A` | `swarm_tasks` | `swarm_tasks` | `keep` | Swarm 编排任务状态机与产物摘要表，直接保留。 | `python/packages/ello/src/ello/models/swarm.py` |
| `DB-035` | `M1-A` | `swarm_telemetry_summaries` | `swarm_telemetry_summaries` | `keep` | Swarm 遥测聚合汇总表（支撑 telemetry export），直接保留。 | `python/packages/ello/src/ello/models/swarm.py` |
| `DB-036` | `M1-A` | `verification_receipts` | `verification_receipts` | `keep` | Swarm 校验器独立验收回执表，直接保留。 | `python/packages/ello/src/ello/models/swarm.py` |
| `DB-037` | `M1-A` | `work_item_comments` | `work_item_comments` | `keep` | WorkItem 评论记录表，直接保留。 | `python/packages/ello/src/ello/models/work_item.py` |
| `DB-038` | `M1-A` | `work_item_links` | `work_item_links` | `keep` | WorkItem 关联外部资源与附件链接表，直接保留。 | `python/packages/ello/src/ello/models/work_item.py` |
| `DB-039` | `M1-A` | `work_items` | `work_items` | `keep` | 跨 Bot 工作项主表（树形层级与状态机），直接保留。 | `python/packages/ello/src/ello/models/work_item.py` |
| `DB-040` | `M1-A` | `workflow_runs` | `workflow_runs` | `keep` | Cron 与事件触发自动化运行历史表，直接保留。 | `python/packages/ello/src/ello/models/workflow.py` |
| `DB-041` | `M1-A` | `workflows` | `workflows` | `keep` | 自动化调度规则定义表，直接保留。 | `python/packages/ello/src/ello/models/workflow.py` |
| `DB-042` | `M1-A` | `worktree_leases` | `worktree_leases` | `keep` | 4 级 Worktree 与 Workbench 进程租约持久化表，直接保留。 | `python/packages/ello/src/ello/models/workspace.py` |
| `DB-043` | `M1-A` | `worktrees` | `worktrees` | `keep` | Git Worktree 托管状态与分支映射表，直接保留。 | `python/packages/ello/src/ello/models/workspace.py` |

## 4. Global SSE 实时事件（`GET /v1/events/stream`）

| ID | Wave | Event | Entity | 说明 | 状态 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `RT-SSE-G-001` | `M1-B` | `entity.changed` | `bot` | Global SSE 实体增量变更帧（entity=bot, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-002` | `M1-B` | `entity.changed` | `bot_folder` | Global SSE 实体增量变更帧（entity=bot_folder, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-003` | `M1-B` | `entity.changed` | `project` | Global SSE 实体增量变更帧（entity=project, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-004` | `M1-B` | `entity.changed` | `worktree` | Global SSE 实体增量变更帧（entity=worktree, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-005` | `M1-B` | `entity.changed` | `session` | Global SSE 实体增量变更帧（entity=session, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-006` | `M1-B` | `entity.changed` | `run` | Global SSE 实体增量变更帧（entity=run, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-007` | `M1-B` | `entity.changed` | `run_queue` | Global SSE 实体增量变更帧（entity=run_queue, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-008` | `M1-B` | `entity.changed` | `inbox` | Global SSE 实体增量变更帧（entity=inbox, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-009` | `M2-B` | `entity.changed` | `swarm_task` | Global SSE 实体增量变更帧（entity=swarm_task, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-010` | `M2-B` | `entity.changed` | `swarm_dispatch` | Global SSE 实体增量变更帧（entity=swarm_dispatch, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-011` | `M2-B` | `entity.changed` | `bot_message` | Global SSE 实体增量变更帧（entity=bot_message, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-012` | `M1-B` | `entity.changed` | `work_item` | Global SSE 实体增量变更帧（entity=work_item, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-013` | `M2-B` | `entity.changed` | `workflow` | Global SSE 实体增量变更帧（entity=workflow, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-014` | `M2-B` | `entity.changed` | `workflow_run` | Global SSE 实体增量变更帧（entity=workflow_run, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-015` | `M2-B` | `entity.changed` | `connector` | Global SSE 实体增量变更帧（entity=connector, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-016` | `M2-B` | `entity.changed` | `outbox` | Global SSE 实体增量变更帧（entity=outbox, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-017` | `M1-B` | `entity.changed` | `code_comment` | Global SSE 实体增量变更帧（entity=code_comment, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-018` | `M1-B` | `entity.changed` | `memory` | Global SSE 实体增量变更帧（entity=memory, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-019` | `M1-B` | `entity.changed` | `memory_tidy` | Global SSE 实体增量变更帧（entity=memory_tidy, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-020` | `M1-B` | `entity.changed` | `models` | Global SSE 实体增量变更帧（entity=models, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-021` | `M1-B` | `entity.changed` | `harness` | Global SSE 实体增量变更帧（entity=harness, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-022` | `M1-B` | `entity.changed` | `fs` | Global SSE 实体增量变更帧（entity=fs, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-023` | `M1-B` | `entity.changed` | `git` | Global SSE 实体增量变更帧（entity=git, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-024` | `M2-B` | `entity.changed` | `browser` | Global SSE 实体增量变更帧（entity=browser, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-025` | `M2-B` | `entity.changed` | `design` | Global SSE 实体增量变更帧（entity=design, op=created\|updated\|deleted） | `pending` |
| `RT-SSE-G-026` | `M1-A` | `entity.changed` | `device` | Global SSE 实体增量变更帧（entity=device, op=created\|updated\|deleted） | `parity-verified` |
| `RT-SSE-G-027` | `M1-A` | `entity.changed` | `host_bridge` | Global SSE 实体增量变更帧（entity=host_bridge, op=created\|updated\|deleted） | `parity-verified` |
| `RT-SSE-G-028` | `M1-A` | `entity.changed` | `settings` | Global SSE 实体增量变更帧（entity=settings, op=created\|updated\|deleted） | `parity-verified` |
| `RT-SSE-G-029` | `M2-B` | `browser.tab_updated` | `browser` | 浏览器标签页权威状态变更（强制使用 browser_tab_id，禁用 browser_page_id） | `pending` |
| `RT-SSE-G-030` | `M2-B` | `design.annotations_changed` | `design` | 多端未发送页面批注草稿同步事件 | `pending` |
| `RT-SSE-G-031` | `M2-B` | `swarm.task_updated` | `swarm_task` | Swarm 任务状态与权威 active_dispatch_id 变更事件 | `pending` |
| `RT-SSE-G-032` | `M2-B` | `swarm.dispatch_updated` | `swarm_dispatch` | Swarm 派发尝试与 Fencing 状态变更事件 | `pending` |
| `RT-SSE-G-033` | `M2-B` | `bot.message_created` | `bot_message` | Bot 邮箱新消息入队通知事件 | `pending` |
| `RT-SSE-G-034` | `M2-B` | `bot.message_consumed` | `bot_message` | Bot 邮箱消息已消费通知事件 | `pending` |
| `RT-SSE-G-035` | `M1-A` | `resync_required` | `system` | 游标淘汰/超前/非法/慢消费者重同步通知帧（不推进 Last-Event-ID） | `parity-verified` |
| `RT-SSE-G-036` | `M1-A` | `: ping` | `system` | 15s 心跳注释帧，用于全平台（尤其 Windows）写错断连即时检测 | `parity-verified` |

## 5. Session SSE 实时事件（`GET /v1/sessions/{session_id}/stream`）

| ID | Wave | Event | 说明 | 状态 |
| :--- | :--- | :--- | :--- | :--- |
| `RT-SSE-S-001` | `M1-B` | `run.state` | Run 生命周期状态迁移（queued/running/completed/failed/cancelled） | `pending` |
| `RT-SSE-S-002` | `M1-B` | `text.delta` | 模型输出文本增量片段 | `pending` |
| `RT-SSE-S-003` | `M1-B` | `thinking.delta` | 推理思考过程增量片段 | `pending` |
| `RT-SSE-S-004` | `M1-B` | `tool.started` | 工具调用开始通知 | `pending` |
| `RT-SSE-S-005` | `M1-B` | `tool.delta` | 工具执行流式输出增量 | `pending` |
| `RT-SSE-S-006` | `M1-B` | `tool.finished` | 工具调用完成与脱敏结果 | `pending` |
| `RT-SSE-S-007` | `M1-B` | `approval.requested` | HITL 工具/权限审批挂起请求 | `pending` |
| `RT-SSE-S-008` | `M1-B` | `approval.resolved` | HITL 审批结果回传与恢复 | `pending` |
| `RT-SSE-S-009` | `M1-B` | `context.updated` | 上下文窗口 Token 统计与压缩状态更新 | `pending` |
| `RT-SSE-S-010` | `M2-A` | `subagent.started` | 子代理启动事件 | `pending` |
| `RT-SSE-S-011` | `M2-A` | `subagent.progress` | 子代理执行进度更新 | `pending` |
| `RT-SSE-S-012` | `M2-A` | `subagent.completed` | 子代理执行完成摘要 | `pending` |
| `RT-SSE-S-013` | `M1-B` | `queue.updated` | 会话 Run 排队槽位变更事件 | `pending` |
| `RT-SSE-S-014` | `M2-B` | `browser.agent_cursor` | 受控浏览器虚拟光标与动作指示（强制 browser_tab_id） | `pending` |
| `RT-SSE-S-015` | `M2-B` | `browser.handoff_required` | 人工接管 Handoff 请求（passkey/captcha/login/payment/permission/other） | `pending` |
| `RT-SSE-S-016` | `M1-B` | `workbench.command` | Workbench 前端面板联动指令事件 | `pending` |
| `RT-SSE-S-017` | `M1-B` | `suggestion.generated` | 后续建议操作生成事件 | `pending` |
| `RT-SSE-S-018` | `M1-B` | `system.notice` | 会话内系统提示与降级通知 | `pending` |
| `RT-SSE-S-019` | `M1-B` | `error` | 会话内结构化错误事件 | `pending` |
| `RT-SSE-S-020` | `M1-B` | `resync_required` | 单会话 512 帧重放窗口溢出或游标非法重同步指令 | `pending` |
| `RT-SSE-S-021` | `M1-B` | `: ping` | 15s 心跳注释帧 + 显式 /cancel 取消防 LLM 空烧 Token | `pending` |

## 6. WebSocket 端点、控制帧与 JSON-RPC 2.0 方法

| ID | Wave | Endpoint | 协议 | 帧/方法 | 方向 | 说明 | 状态 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `RT-WS-001` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `handshake_auth` | `client->server` | 常时 Bearer/StreamTicket 鉴权与设备级连接索引（吊销时 4401 毫秒级踢断） | `pending` |
| `RT-WS-002` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `binary_output_and_replay` | `server->client` | 历史环形缓冲二进制回放与实时 PTY 二进制流输出 | `pending` |
| `RT-WS-003` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `replay_done` | `server->client` | 历史回放结束控制帧（JSON type=replay_done） | `pending` |
| `RT-WS-004` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `input` | `client->server` | 客户端终端输入帧（二进制或 JSON type=input） | `pending` |
| `RT-WS-005` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `resize` | `client->server` | 终端窗口 cols/rows 尺寸调整控制帧（JSON type=resize） | `pending` |
| `RT-WS-006` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `ping/pong` | `bidirectional` | 心跳保活与空闲/Pong 超时断连清理 | `pending` |
| `RT-WS-007` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `process` | `server->client` | 前台子进程活跃状态与进程标签推送帧（JSON type=process） | `pending` |
| `RT-WS-008` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `exit` | `server->client` | PTY 进程退出码通知帧（JSON type=exit） | `pending` |
| `RT-WS-009` | `M1-B` | `WS /v1/terminals/{tid}/ws` | `terminal_ws` | `error` | `server->client` | 非法控制帧或会话错误通知帧（JSON type=error） | `pending` |
| `RT-WS-010` | `M2-A` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `handshake_auth_and_4401` | `client->server` | HostBridge 反向长连常时鉴权、排水拒连（1001）与设备吊销 4401 踢断 | `pending` |
| `RT-WS-011` | `M2-A` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `host.register` | `client->server` | 执行宿主注册能力列表（capabilities）与租约纪元（lease_epoch） | `pending` |
| `RT-WS-012` | `M2-A` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `host.heartbeat` | `client->server` | 执行宿主周期心跳保活与状态续租 | `pending` |
| `RT-WS-013` | `M2-A` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `host.unregister` | `client->server` | 执行宿主优雅下线注销 | `pending` |
| `RT-WS-014` | `M2-B` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `browser.event` | `client->server` | 桌面端上报 browser.tab_updated 等浏览器权威事件（禁用 browser_page_id） | `pending` |
| `RT-WS-015` | `M2-B` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `browser.action` | `server->client` | 主脑下发受控浏览器操作至桌面宿主（断线自动同构降级 Headless） | `pending` |
| `RT-WS-016` | `M2-B` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `computer.*` | `server->client` | 主脑下发 Computer Use 指令至 macos_computer_use 宿主（离线诚实报 503） | `pending` |
| `RT-WS-017` | `M2-A` | `WS /v1/hosts/bridge` | `jsonrpc_2.0` | `host.exec.*` | `server->client` | RFC-3A 无状态 ello-node 远程执行方法族（严格 capability 白名单 + 50MB 产物上传） | `pending` |

## 7. 旧 CLI 命令与三二进制去向划分（`ello` / `ello-server` / `ello-node`）

| ID | Wave | 旧 CLI 命令 | 目标二进制 | 新命令 | 划分依据 | 旧源码 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `CLI-001` | `M1-A` | `ello serve` | `ello-server` | `ello-server serve` | 主脑常驻守护进程，与轻量 cli/ 物理隔离（不做 exec 转发） | `python/packages/ello/src/ello/cli/serve.py` |
| `CLI-002` | `M1-A` | `ello db migrate` | `ello-server` | `ello-server db migrate` | 直连本地 SQLite 执行 goose 迁移，必须留在 ello-server | `python/packages/ello/src/ello/cli/serve.py` |
| `CLI-003` | `M2-B` | `ello telemetry export` | `ello-server` | `ello-server telemetry export` | 直连 SQLite 导出遥测指标，留在 ello-server | `python/packages/ello/src/ello/cli/serve.py` |
| `CLI-004` | `M1-A` | `ello devices list (offline)` | `ello-server` | `ello-server devices list --offline` | 服务未启动时直连本地 SQLite 应急查看已配对设备 | `python/packages/ello/src/ello/cli/devices_cli.py` |
| `CLI-005` | `M1-A` | `ello devices revoke (offline)` | `ello-server` | `ello-server devices revoke --offline` | 服务未启动时直连本地 SQLite 应急吊销设备 Token | `python/packages/ello/src/ello/cli/devices_cli.py` |
| `CLI-006` | `M2-A` | `ello node (RFC-3A)` | `ello-node` | `ello-node run` | 无状态跨机执行节点，零 SQLite、零 biz/dal，独立单二进制 | `python/packages/ello/src/ello/services/host_bridge/bridge.py` |
| `CLI-007` | `M2-B` | `ello token` | `ello` | `ello token` | 查看或轮换本机控制面访问凭据 | `python/packages/ello/src/ello/cli/serve.py` |
| `CLI-008` | `M2-B` | `ello config check` | `ello` | `ello config check` | 校验客户端/连接配置合法性 | `python/packages/ello/src/ello/cli/serve.py` |
| `CLI-009` | `M2-B` | `ello doctor` | `ello` | `ello doctor` | 连通性与本机控制面健康自检 | `python/packages/ello/src/ello/cli/serve.py` |
| `CLI-010` | `M2-B` | `ello devices list` | `ello` | `ello devices list` | 经控制面 HTTP/UDS 列出在线已配对设备 | `python/packages/ello/src/ello/cli/devices_cli.py` |
| `CLI-011` | `M2-B` | `ello devices revoke` | `ello` | `ello devices revoke` | 经控制面 HTTP/UDS 吊销设备并触发 WS 4401 踢断 | `python/packages/ello/src/ello/cli/devices_cli.py` |
| `CLI-012` | `M2-B` | `ello memory search` | `ello` | `ello memory search` | Agent 内部桥接检索记忆 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-013` | `M2-B` | `ello memory read` | `ello` | `ello memory read` | Agent 内部桥接读取记忆文档 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-014` | `M2-B` | `ello memory write` | `ello` | `ello memory write` | Agent 内部桥接写入记忆文档 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-015` | `M2-B` | `ello ask` | `ello` | `ello ask` | Agent 向人类发起结构化提问卡片 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-016` | `M2-B` | `ello browser tabs` | `ello` | `ello browser tabs` | 列出受控浏览器标签页 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-017` | `M2-B` | `ello browser open` | `ello` | `ello browser open` | 打开受控浏览器标签页 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-018` | `M2-B` | `ello browser snapshot` | `ello` | `ello browser snapshot` | 抓取页面可访问性树与元素引用快照 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-019` | `M2-B` | `ello browser action` | `ello` | `ello browser action` | 执行单步浏览器交互动作 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-020` | `M2-B` | `ello browser batch` | `ello` | `ello browser batch` | 批量执行浏览器动作序列 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-021` | `M2-B` | `ello browser close` | `ello` | `ello browser close` | 关闭指定浏览器标签页 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-022` | `M2-B` | `ello browser handoff-resume` | `ello` | `ello browser handoff-resume` | 人工接管完成后恢复 Agent 浏览器控制权 | `python/packages/ello/src/ello/cli/agent_cli.py` |
| `CLI-023` | `M2-B` | `ello bot create` | `ello` | `ello bot create` | 向人类提议创建新 Bot 审批卡 | `python/packages/ello/src/ello/cli/bot_cli.py` |
| `CLI-024` | `M2-B` | `ello github status` | `ello` | `ello github status` | 查询 GitHub 连接状态与鉴权信息 | `python/packages/ello/src/ello/cli/github_cli.py` |
| `CLI-025` | `M2-B` | `ello github pr-view` | `ello` | `ello github pr-view` | 查看 PR 状态、检查与评审摘要 | `python/packages/ello/src/ello/cli/github_cli.py` |
| `CLI-026` | `M2-B` | `ello github watch-pr` | `ello` | `ello github watch-pr` | 创建 PR 事件一次性监听等待 | `python/packages/ello/src/ello/cli/github_cli.py` |
| `CLI-027` | `M2-B` | `ello github unwatch` | `ello` | `ello github unwatch` | 取消 PR 事件监听等待 | `python/packages/ello/src/ello/cli/github_cli.py` |
| `CLI-028` | `M2-B` | `ello items list` | `ello` | `ello items list` | 列出跨 Bot 工作项 | `python/packages/ello/src/ello/cli/items_cli.py` |
| `CLI-029` | `M2-B` | `ello items show` | `ello` | `ello items show` | 查看单个工作项详情与评论 | `python/packages/ello/src/ello/cli/items_cli.py` |
| `CLI-030` | `M2-B` | `ello items create` | `ello` | `ello items create` | 创建跨 Bot 工作项 | `python/packages/ello/src/ello/cli/items_cli.py` |
| `CLI-031` | `M2-B` | `ello items update` | `ello` | `ello items update` | 更新工作项状态、说明或关联 | `python/packages/ello/src/ello/cli/items_cli.py` |
| `CLI-032` | `M2-B` | `ello items done` | `ello` | `ello items done` | 校验门禁并标记工作项完成 | `python/packages/ello/src/ello/cli/items_cli.py` |
| `CLI-033` | `M2-B` | `ello space terminal run` | `ello` | `ello space terminal run` | 在受管工作台终端执行命令并绑定租约 | `python/packages/ello/src/ello/cli/space_cli.py` |
| `CLI-034` | `M2-B` | `ello space browser open` | `ello` | `ello space browser open` | 在工作台侧栏打开预览页面 | `python/packages/ello/src/ello/cli/space_cli.py` |
| `CLI-035` | `M2-B` | `ello space file open` | `ello` | `ello space file open` | 在工作台打开指定文件与行号 | `python/packages/ello/src/ello/cli/space_cli.py` |
| `CLI-036` | `M2-B` | `ello space stage` | `ello` | `ello space stage` | 暂存工作台交付产物与视觉证据 | `python/packages/ello/src/ello/cli/space_cli.py` |
| `CLI-037` | `M2-B` | `ello space list` | `ello` | `ello space list` | 列出当前工作台活跃资源与租约 | `python/packages/ello/src/ello/cli/space_cli.py` |
| `CLI-038` | `M2-B` | `ello space cleanup` | `ello` | `ello space cleanup` | 清理当前工作台资源与子进程树 | `python/packages/ello/src/ello/cli/space_cli.py` |
| `CLI-039` | `M2-B` | `ello swarm spawn` | `ello` | `ello swarm spawn` | 派生 Swarm 协作任务与 Worker | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-040` | `M2-B` | `ello swarm status` | `ello` | `ello swarm status` | 查询 Swarm 任务与派发状态 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-041` | `M2-B` | `ello swarm reassign` | `ello` | `ello swarm reassign` | 重新指派 Swarm 任务并推进 Fencing 纪元 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-042` | `M2-B` | `ello swarm submit` | `ello` | `ello swarm submit` | Worker 提交任务交付与检验证据 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-043` | `M2-B` | `ello swarm review` | `ello` | `ello swarm review` | 校验器提交独立审核结论 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-044` | `M2-B` | `ello swarm complete` | `ello` | `ello swarm complete` | 终结并归档 Swarm 任务 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-045` | `M2-B` | `ello mail send` | `ello` | `ello mail send` | 向其他 Bot 发送异步邮箱消息 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-046` | `M2-B` | `ello mail ask` | `ello` | `ello mail ask` | 向其他 Bot 发起需要答复的提问 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-047` | `M2-B` | `ello mail inbox` | `ello` | `ello mail inbox` | 拉取当前 Bot 未读邮箱消息 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-048` | `M2-B` | `ello mail reply` | `ello` | `ello mail reply` | 按消息 ID 回复邮箱对话 | `python/packages/ello/src/ello/cli/swarm_cli.py` |
| `CLI-049` | `M2-B` | `ello worktree list` | `ello` | `ello worktree list` | 列出项目托管 Git Worktree | `python/packages/ello/src/ello/cli/worktree_cli.py` |
| `CLI-050` | `M2-B` | `ello worktree create` | `ello` | `ello worktree create` | 创建独立 Git Worktree 并绑定租约 | `python/packages/ello/src/ello/cli/worktree_cli.py` |
| `CLI-051` | `M2-B` | `ello worktree release` | `ello` | `ello worktree release` | 释放并清理托管 Git Worktree | `python/packages/ello/src/ello/cli/worktree_cli.py` |
| `CLI-052` | `M2-B` | `ello worktree handover` | `ello` | `ello worktree handover` | 将 Worktree 所有权安全交接给其他 Bot | `python/packages/ello/src/ello/cli/worktree_cli.py` |

## 8. 核心与领域错误码对照

| ID | Wave | 错误码 | HTTP | 可重试 | 领域 | 说明 | 旧源码 |
| :--- | :--- | :--- | ---: | :--- | :--- | :--- | :--- |
| `ERR-001` | `M1-A` | `INVALID_REQUEST` | 400 | `false` | `core` | 客户端请求参数或语义非法 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-002` | `M1-A` | `VALIDATION_ERROR` | 422 | `false` | `core` | 请求体或查询参数结构校验失败 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-003` | `M1-A` | `UNAUTHORIZED` | 401 | `false` | `auth` | 身份凭据无效、已吊销或已过期 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-004` | `M1-A` | `MISSING_AUTH` | 401 | `false` | `auth` | 缺少必需的认证头或 StreamTicket | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-005` | `M1-A` | `PAIRING_CODE_INVALID` | 401 | `false` | `auth` | 配对码不存在、已过期或已消费（统一 401 防枚举） | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-006` | `M1-A` | `FORBIDDEN` | 403 | `false` | `auth` | 角色或作用域无权执行该操作 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-007` | `M1-A` | `CONFLICT` | 409 | `false` | `core` | 通用资源状态冲突 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-008` | `M1-A` | `PAYLOAD_TOO_LARGE` | 413 | `false` | `core` | 请求载荷超过 BodyLimit 上限 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-009` | `M1-A` | `RATE_LIMITED` | 429 | `true` | `core` | 命中限流策略（返回 Retry-After 头） | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-010` | `M1-A` | `SERVICE_UNAVAILABLE` | 503 | `true` | `core` | 依赖服务暂时不可用 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-011` | `M1-A` | `INTERNAL_ERROR` | 500 | `false` | `core` | 未捕获内部错误（不泄漏堆栈） | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-012` | `M1-A` | `REVISION_CONFLICT` | 409 | `true` | `core` | 乐观锁 expected_revision 版本号冲突 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-013` | `M1-B` | `ETAG_CONFLICT` | 409 | `true` | `workspace` | 文件 ETag 乐观锁并发写冲突 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-014` | `M1-B` | `MODEL_UNAVAILABLE` | 503 | `true` | `harness` | 目标模型不可用，可携带 fallback_model 建议 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-015` | `M1-B` | `TOS_VIOLATION` | 403 | `false` | `harness` | 上游条款熔断拒绝 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-016` | `M1-B` | `HARD_BLOCKED_L3` | 403 | `false` | `permissions` | 命中 L3 不可绕过安全红线 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-017` | `M1-A` | `IDEMPOTENCY_CONFLICT` | 409 | `false` | `core` | 同一 Idempotency-Key 复用于不同方法/路由/载荷哈希 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-018` | `M1-B` | `RUN_ACTIVE` | 409 | `true` | `session` | 会话已有活跃 Run 阻止冲突变更 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-019` | `M1-A` | `SERVER_DRAINING` | 503 | `true` | `core` | 服务端有序停机排水中拒绝新任务 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-020` | `M1-A` | `RESOURCE_NOT_FOUND` | 404 | `false` | `core` | 控制面目标实体不存在 | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-021` | `M1-A` | `INVALID_URI` | 400 | `false` | `core` | 不符合 ello:// 复数集合规范的资源 URI | `python/packages/ello/src/ello/core/errors.py` |
| `ERR-022` | `M1-B` | `MEMORY_NOT_FOUND` | 404 | `false` | `memory` | 记忆文件或条目不存在 | `python/packages/ello/src/ello/api/errors.py` |
| `ERR-023` | `M1-B` | `MEMORY_CONFLICT` | 409 | `true` | `memory` | 记忆写入并发冲突 | `python/packages/ello/src/ello/api/errors.py` |
| `ERR-024` | `M1-B` | `MEMORY_LIMIT` | 400 | `false` | `memory` | 记忆条目或字节超出配额上限 | `python/packages/ello/src/ello/api/errors.py` |
| `ERR-025` | `M1-B` | `MEMORY_INVALID` | 400 | `false` | `memory` | 记忆内容或主题格式非法 | `python/packages/ello/src/ello/api/errors.py` |
| `ERR-026` | `M1-A` | `INVALID_PARAMETER` | 400 | `false` | `core` | 通用参数校验错误 | `python/packages/ello/src/ello/api/errors.py` |
| `ERR-027` | `M1-B` | `INVALID_BOT_NAME` | 400 | `false` | `bot` | Bot 名称不符合单一命名约束 | `python/packages/ello/src/ello/services/bots/errors.py` |
| `ERR-028` | `M1-B` | `BOT_NAME_CONFLICT` | 409 | `false` | `bot` | Bot 名称已被占用 | `python/packages/ello/src/ello/services/bots/errors.py` |
| `ERR-029` | `M1-B` | `BOT_DELETE_POLICY_VIOLATION` | 400 | `false` | `bot` | 存在受保护/活跃关联不允许直接删除 Bot | `python/packages/ello/src/ello/services/bots/errors.py` |
| `ERR-030` | `M1-B` | `BOT_PROJECT_FORBIDDEN` | 403 | `false` | `bot` | Bot 未授权访问目标项目 | `python/packages/ello/src/ello/services/bots/errors.py` |
| `ERR-031` | `M1-B` | `BOT_ARCHIVED` | 409 | `false` | `bot` | 目标 Bot 已归档不可写 | `python/packages/ello/src/ello/services/bots/errors.py` |
| `ERR-032` | `M1-B` | `INVALID_CURSOR` | 400 | `false` | `core` | 分页游标非法或篡改 | `python/packages/ello/src/ello/services/bots/errors.py` |
| `ERR-033` | `M2-B` | `TAB_OWNERSHIP_FORBIDDEN` | 403 | `false` | `browser` | 无权操作他人持有的浏览器标签页 | `python/packages/ello/src/ello/services/browser/errors.py` |
| `ERR-034` | `M2-B` | `BROWSER_DRIVER_ERROR` | 502 | `true` | `browser` | 底层浏览器驱动执行失败 | `python/packages/ello/src/ello/services/browser/errors.py` |
| `ERR-035` | `M2-B` | `BROWSER_EXPECTED_URL_MISMATCH` | 409 | `false` | `browser` | 动作执行前页面 URL 与预期不符（防误点） | `python/packages/ello/src/ello/services/browser/errors.py` |
| `ERR-036` | `M2-B` | `SECRET_REF_RESOLUTION_FAILED` | 400 | `false` | `browser` | 凭据引用解析失败（不暴露明文） | `python/packages/ello/src/ello/services/browser/errors.py` |
| `ERR-037` | `M2-B` | `INVALID_PROFILE_ID` | 400 | `false` | `browser` | 浏览器 Profile ID 非法 | `python/packages/ello/src/ello/services/browser/errors.py` |
| `ERR-038` | `M2-B` | `BROWSER_HANDOFF_ACTIVE` | 409 | `false` | `browser` | 标签页正处于人工接管态，拒绝 Agent 并发操作 | `python/packages/ello/src/ello/services/browser/errors.py` |
| `ERR-039` | `M2-B` | `CONNECTOR_ADAPTER_NOT_REGISTERED` | 400 | `false` | `connector` | 未注册目标连接器适配器 | `python/packages/ello/src/ello/services/connectors/errors.py` |
| `ERR-040` | `M2-B` | `CONNECTOR_INVALID_CONFIG` | 400 | `false` | `connector` | 连接器配置字段校验失败 | `python/packages/ello/src/ello/services/connectors/errors.py` |
| `ERR-041` | `M2-B` | `CONNECTOR_SECRET_ERROR` | 400 | `false` | `connector` | 连接器密钥缺失或解密失败 | `python/packages/ello/src/ello/services/connectors/errors.py` |
| `ERR-042` | `M2-B` | `CONNECTOR_STATE_ERROR` | 409 | `true` | `connector` | 连接器当前生命周期状态不允许该变更 | `python/packages/ello/src/ello/services/connectors/errors.py` |
| `ERR-043` | `M2-B` | `DELIVERY_FAILED` | 502 | `true` | `connector` | 外部连接器出站投递失败 | `python/packages/ello/src/ello/services/connectors/errors.py` |
| `ERR-044` | `M2-B` | `GITHUB_VALIDATION_ERROR` | 400 | `false` | `github` | GitHub 参数或仓库坐标校验失败 | `python/packages/ello/src/ello/services/github/errors.py` |
| `ERR-045` | `M2-B` | `GITHUB_AUTH_ERROR` | 401 | `false` | `github` | gh CLI 未登录或凭据失效 | `python/packages/ello/src/ello/services/github/errors.py` |
| `ERR-046` | `M2-B` | `GITHUB_WEBHOOK_SIGNATURE_INVALID` | 401 | `false` | `github` | GitHub Webhook HMAC 签名验签失败 | `python/packages/ello/src/ello/services/github/errors.py` |
| `ERR-047` | `M2-B` | `GITHUB_FORBIDDEN_OPERATION` | 403 | `false` | `github` | 越权或高危 GitHub 写操作被拒绝 | `python/packages/ello/src/ello/services/github/errors.py` |
| `ERR-048` | `M2-B` | `GITHUB_RATE_LIMITED` | 429 | `true` | `github` | 触发 GitHub API 速率限制 | `python/packages/ello/src/ello/services/github/errors.py` |
| `ERR-049` | `M1-B` | `HARNESS_AUTH_REQUIRED` | 401 | `false` | `harness` | 外部 Harness 需要重新登录认证 | `python/packages/ello/src/ello/services/harness/errors.py` |
| `ERR-050` | `M1-B` | `HARNESS_QUOTA_EXCEEDED` | 429 | `true` | `harness` | 外部 Harness 额度耗尽（可附带备选模型） | `python/packages/ello/src/ello/services/harness/errors.py` |
| `ERR-051` | `M1-B` | `HARNESS_TOS_SUSPENDED` | 403 | `false` | `harness` | 外部 Harness 账号条款受限 | `python/packages/ello/src/ello/services/harness/errors.py` |
| `ERR-052` | `M1-B` | `HARNESS_PROCESS_ERROR` | 502 | `false` | `harness` | 外部 Harness 子进程异常退出 | `python/packages/ello/src/ello/services/harness/errors.py` |
| `ERR-053` | `M1-B` | `HARNESS_FULL_ACCESS_FORBIDDEN` | 403 | `false` | `harness` | 当前策略禁止 Harness 全权限模式 | `python/packages/ello/src/ello/services/harness/errors.py` |
| `ERR-054` | `M2-A` | `DESKTOP_HOST_UNAVAILABLE` | 503 | `true` | `hostbridge` | 目标执行宿主离线、心跳超时或缺少所需能力 | `python/packages/ello/src/ello/services/host_bridge/errors.py` |
| `ERR-055` | `M1-B` | `INBOX_ALREADY_RESOLVED` | 409 | `false` | `inbox` | 审批卡片已被决策不可重复提交 | `python/packages/ello/src/ello/services/inbox/errors.py` |
| `ERR-056` | `M1-B` | `INBOX_HASH_MISMATCH` | 409 | `false` | `inbox` | 审批卡片确认哈希与待审批载荷不一致 | `python/packages/ello/src/ello/services/inbox/errors.py` |
| `ERR-057` | `M1-B` | `INBOX_INVALID_PAYLOAD` | 400 | `false` | `inbox` | 审批卡片创建载荷格式非法 | `python/packages/ello/src/ello/services/inbox/errors.py` |
| `ERR-058` | `M1-B` | `INBOX_INVALID_RESOLUTION` | 400 | `false` | `inbox` | 审批决策选项不在允许集合内 | `python/packages/ello/src/ello/services/inbox/errors.py` |
| `ERR-059` | `M1-B` | `ITEM_TREE_DEPTH_EXCEEDED` | 400 | `false` | `items` | 工作项父子树深度超出上限 | `python/packages/ello/src/ello/services/items/errors.py` |
| `ERR-060` | `M1-B` | `ITEM_DEPENDENCY_CYCLE` | 409 | `false` | `items` | 工作项依赖关系形成环 | `python/packages/ello/src/ello/services/items/errors.py` |
| `ERR-061` | `M1-B` | `ITEM_HIERARCHY_CYCLE` | 409 | `false` | `items` | 工作项父子层级形成环 | `python/packages/ello/src/ello/services/items/errors.py` |
| `ERR-062` | `M1-B` | `WORK_ITEM_SCOPE_FORBIDDEN` | 403 | `false` | `items` | 调用方 Bot 无权读写该工作项 | `python/packages/ello/src/ello/services/items/errors.py` |
| `ERR-063` | `M1-B` | `WORK_ITEM_GATE_FAILED` | 409 | `false` | `items` | 工作项关闭前置校验门禁未通过 | `python/packages/ello/src/ello/services/items/errors.py` |
| `ERR-064` | `M1-B` | `WORK_ITEM_ILLEGAL_TRANSITION` | 409 | `false` | `items` | 工作项状态机迁移非法 | `python/packages/ello/src/ello/services/items/errors.py` |
| `ERR-065` | `M1-B` | `INVALID_PATH_SEGMENT` | 400 | `false` | `memory` | 记忆文件路径段含越界或非法字符 | `python/packages/ello/src/ello/services/memory/errors.py` |
| `ERR-066` | `M1-B` | `SYMLINK_NOT_ALLOWED` | 400 | `false` | `memory` | 记忆目录拒绝符号链接或 NTFS Junction | `python/packages/ello/src/ello/services/memory/errors.py` |
| `ERR-067` | `M1-B` | `TIDY_RUN_STATE_CONFLICT` | 409 | `false` | `memory` | 记忆整理任务状态冲突 | `python/packages/ello/src/ello/services/memory/errors.py` |
| `ERR-068` | `M1-B` | `TIDY_SNAPSHOT_MISSING` | 409 | `false` | `memory` | 记忆整理回滚快照不存在 | `python/packages/ello/src/ello/services/memory/errors.py` |
| `ERR-069` | `M2-B` | `STALE_DISPATCH` | 409 | `false` | `swarm` | 过期 dispatch_id 命中 Fencing 拦截 | `python/packages/ello/src/ello/services/swarm/errors.py` |
| `ERR-070` | `M2-B` | `SWARM_SCOPE_FORBIDDEN` | 403 | `false` | `swarm` | Bot 跨 Swarm 越权访问被拒绝 | `python/packages/ello/src/ello/services/swarm/errors.py` |
| `ERR-071` | `M2-B` | `SWARM_TARGET_NOT_FOUND` | 404 | `false` | `swarm` | 目标 Swarm 任务或 Bot 不存在 | `python/packages/ello/src/ello/services/swarm/errors.py` |
| `ERR-072` | `M2-B` | `SWARM_INVALID_STATE` | 409 | `false` | `swarm` | Swarm 任务状态迁移非法 | `python/packages/ello/src/ello/services/swarm/errors.py` |
| `ERR-073` | `M1-B` | `WORKBENCH_SCOPE_FORBIDDEN` | 403 | `false` | `workbench` | Workbench 作用域越权拒绝 | `python/packages/ello/src/ello/services/workbench/errors.py` |
| `ERR-074` | `M1-B` | `WORKBENCH_PATH_FORBIDDEN` | 403 | `false` | `workbench` | Workbench 文件路径越界沙箱 | `python/packages/ello/src/ello/services/workbench/errors.py` |
| `ERR-075` | `M1-B` | `WORKBENCH_PROBE_FAILED` | 502 | `true` | `workbench` | Workbench 服务端口探测失败 | `python/packages/ello/src/ello/services/workbench/errors.py` |
| `ERR-076` | `M1-B` | `VISUAL_INVALID_REQUEST` | 400 | `false` | `workbench` | 视觉证据上传请求参数非法 | `python/packages/ello/src/ello/services/workbench/errors.py` |
| `ERR-077` | `M1-B` | `VISUAL_PAYLOAD_TOO_LARGE` | 413 | `false` | `workbench` | 视觉证据超过大小限制 | `python/packages/ello/src/ello/services/workbench/errors.py` |
| `ERR-078` | `M1-B` | `VISUAL_UNSUPPORTED_MEDIA` | 415 | `false` | `workbench` | 视觉证据媒体类型不受支持 | `python/packages/ello/src/ello/services/workbench/errors.py` |
| `ERR-079` | `M2-B` | `WORKFLOW_INVALID_SCHEDULE` | 422 | `false` | `workflow` | Cron 表达式或调度配置非法 | `python/packages/ello/src/ello/services/workflows/errors.py` |
| `ERR-080` | `M2-B` | `WORKFLOW_VALIDATION_ERROR` | 422 | `false` | `workflow` | 工作流定义校验失败 | `python/packages/ello/src/ello/services/workflows/errors.py` |
| `ERR-081` | `M2-B` | `WORKFLOW_CLI_COMPLIANCE_VIOLATION` | 422 | `false` | `workflow` | 工作流触发命令违反合规白名单 | `python/packages/ello/src/ello/services/workflows/errors.py` |
| `ERR-082` | `M2-B` | `WORKFLOW_OVERLAP_SKIPPED` | 409 | `true` | `workflow` | 上一次运行尚未结束，按策略跳过重叠触发 | `python/packages/ello/src/ello/services/workflows/errors.py` |
| `ERR-083` | `M1-B` | `INVALID_PATH` | 400 | `false` | `workspace` | 文件路径语法非法 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-084` | `M1-B` | `INVALID_WORKSPACE_PATH` | 400 | `false` | `workspace` | 工作区根目录或相对路径非法 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-085` | `M1-B` | `PATH_ACCESS_DENIED` | 403 | `false` | `workspace` | 路径越界沙箱、命中敏感路径或 NTFS Junction/ADS 拒绝 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-086` | `M1-B` | `WORKSPACE_CONFLICT` | 409 | `false` | `workspace` | 工作区资源冲突 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-087` | `M1-B` | `WORKTREE_DIRTY` | 409 | `false` | `workspace` | Git Worktree 含未提交改动拒绝破坏性操作 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-088` | `M1-B` | `NOT_A_GIT_REPO` | 400 | `false` | `workspace` | 目标路径不是有效 Git 仓库 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-089` | `M1-B` | `GIT_ERROR` | 400 | `false` | `workspace` | Git 子进程执行失败 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-090` | `M1-B` | `DIFF_STALE` | 409 | `false` | `workspace` | Hunk/Diff 基线已过期需刷新重试 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-091` | `M1-B` | `INVALID_PATH_KIND` | 400 | `false` | `workspace` | 文件/目录类型与预期不符 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-092` | `M1-B` | `FILE_TOO_LARGE` | 413 | `false` | `workspace` | 读取或编辑文件超过大小阈值 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-093` | `M1-B` | `SEARCH_TIMEOUT` | 504 | `true` | `workspace` | 工作区全文搜索超时 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-094` | `M1-B` | `INVALID_SEARCH_QUERY` | 400 | `false` | `workspace` | 搜索正则表达式或过滤参数非法 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-095` | `M1-B` | `INVALID_CODE_COMMENT` | 400 | `false` | `workspace` | 代码评审批注锚点或内容非法 | `python/packages/ello/src/ello/services/workspace/errors.py` |
| `ERR-096` | `M2-B` | `WORKFLOW_INVALID_CURSOR` | 400 | `false` | `workflow` | 工作流列表或运行历史分页游标非法 | `python/packages/ello/src/ello/services/workflows/errors.py` |

## 9. 核心安全护栏与跨平台防线（含 PR #165 全部 7 项 HostBridge 教训）

| ID | Wave | 护栏标识 | 领域 | 必须保持的不变量 | 旧源码 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `SEC-001` | `M1-B` | `workspace_path_sandbox_and_os_root` | `workspace` | 基于 Go 1.25 os.Root 的目录沙箱与路径穿越防御：剥离 Windows 扩展前缀（\\?\、\\.\、\\?\UNC\）后再做根目录边界与敏感路径校验；使用 Go 1.25 os.Root 约束所有工作区与记忆文件读写，杜绝 TOCTOU 竞态越界；拒绝驱动器相对路径（C:foo）、根相对路径（/sub）与空字节注入 | `python/packages/ello/src/ello/services/workspace/_paths.py`, `python/packages/ello/src/ello/services/permissions/paths.py` |
| `SEC-002` | `M1-B` | `windows_ntfs_ads_reserved_names_and_junctions` | `workspace` | Windows NTFS ADS、尾部点空格、保留设备名与 NTFS Directory Junction 拦截：拒绝 NTFS Alternate Data Streams（::$DATA、:stream）、尾部点或空格（key.pem.）；拒绝 Windows 保留设备名（CON/PRN/AUX/NUL/COM1-9/LPT1-9，含带扩展名变体）；通过 os.Lstat + Windows 重解析点（Reparse Point）检测 NTFS Directory Junction，不依赖仅查 symlink，绝不调 cmd.exe mklink，卸载时只删 Junction 本身 | `python/packages/ello/src/ello/services/workspace/_paths.py`, `python/packages/ello/src/ello/services/permissions/paths.py` |
| `SEC-003` | `M1-A` | `uri_single_decode_and_http_smuggling_guard` | `netguard` | file:// 单次解码防二次绕过与 HTTP/Proxy URL 防走私守卫：file:// URI 仅执行一次解码并在解码后重验沙箱边界；校验 HTTP/Proxy/CLI BaseURL 拒绝 #、?、userinfo、路径穿越走私与公网明文 HTTP 泄漏 Token | `python/packages/ello/src/ello/core/uris.py`, `python/packages/ello/src/ello/middleware/network_boundary.py` |
| `SEC-004` | `M1-A` | `secret_redactor_pipeline` | `realtime` | SecretRedactor 全链路凭据脱敏（日志、SSE、工具输出、OTel Span）：覆盖 API Key、Bearer Token、JWT、私钥 PEM、连接串密码等高敏模式；覆盖 Global SSE、Session SSE、内部工具输出与日志记录器，绝不明文落盘或广播 | `python/packages/ello/src/ello/services/realtime/redaction.py`, `python/packages/ello/src/ello/services/realtime/redaction_patterns.py`, `python/packages/ello/src/ello/tracing/redaction.py` |
| `SEC-005` | `M1-A` | `ed25519_pairing_and_device_token_revocation` | `auth` | Ed25519 宿主身份签名、ello://pair 配对挑战、设备级可吊销 Token 与 WS 4401 踢断：宿主 Ed25519 密钥对签发挑战，配对码一次性消费并统一返回 401 PAIRING_CODE_INVALID 防枚举；所有 Token 校验使用常时比较（crypto/subtle.ConstantTimeCompare），严格隔离 local_admin / remote_mobile / remote_node 角色；吊销设备后毫秒级推送 WS 4401 踢断该设备名下全部活跃连接 | `python/packages/ello/src/ello/api/auth.py`, `python/packages/ello/src/ello/services/auth/identity.py`, `python/packages/ello/src/ello/services/auth/device_service.py`, `python/packages/ello/src/ello/services/auth/principal.py` |
| `SEC-006` | `M1-A` | `network_boundary_tailscale_whois_and_body_limit` | `netguard` | Loopback/LAN/Tailscale CIDR 边界守卫、~80 行标准库 LocalAPI WhoIs 与 BodyLimit/幂等：非回环来源强制按绑定模式验证 LAN/Tailscale CGNAT（100.64.0.0/10）与 LocalAPI WhoIs 身份；全局 BodyLimit 拦截超限载荷返回 413，写接口 Idempotency-Key 校验方法+路径+规范体 SHA-256 | `python/packages/ello/src/ello/middleware/network_boundary.py`, `python/packages/ello/src/ello/middleware/body_limit.py`, `python/packages/ello/src/ello/api/errors.py` |
| `SEC-007` | `M1-B` | `four_level_permission_lexer_and_l3_hard_block` | `permissions` | 4 级权限词法/AST 分析器（L0-L3）与 Windows/PowerShell 逃逸防御：归一化 .exe 后缀与大小写、PowerShell 反斜杠与嵌套壳调用（bash -c / pwsh -EncodedCommand / cmd /c）；命中 L3（密码管理器/钥匙串/凭据库/沙箱逃逸）不可绕过直接返回 403 HARD_BLOCKED_L3 | `python/packages/ello/src/ello/services/permissions/engine.py`, `python/packages/ello/src/ello/services/permissions/shell_lexer.py`, `python/packages/ello/src/ello/services/permissions/shell_ast.py`, `python/packages/ello/src/ello/services/permissions/shell_rules.py`, `python/packages/ello/src/ello/services/permissions/shell_host_rules.py` |
| `SEC-008` | `M1-A` | `four_level_lease_and_process_tree_isolation` | `proc` | 4 级租约管理器、Windows Job Object + SID 与 POSIX PGID 进程树清场：Windows 使用 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 绑定子进程树，重复挂载不误杀存活进程；释放进程组或强杀子进程时不持有写背压锁，避免 PTY 刷屏死锁；ConPTY 落齐 4 条护栏（编码/防死锁/退出回收/尺寸竞态） | `python/packages/ello/src/ello/services/workbench/lease_manager.py`, `python/packages/ello/src/ello/services/workbench/_win_job.py`, `python/packages/ello/src/ello/services/workspace/pty/process_tree.py`, `python/packages/ello/src/ello/services/workspace/pty/_win_job.py` |
| `SEC-009` | `M2-A` | `hostbridge_lesson_1_no_cancelled_error_eviction` | `hostbridge` | PR #165 教训 1：禁止因单次调用 context.Canceled/CancelledError 误踢在线执行宿主：调用方主动取消单次 RPC 超时或撤回时，仅取消该 pending 请求，严禁注销宿主连接或踢断整条 WS | `python/packages/ello/src/ello/services/host_bridge/bridge.py`, `python/packages/ello/src/ello/services/host_bridge/registry.py` |
| `SEC-010` | `M2-A` | `hostbridge_lesson_2_strict_capability_allowlist` | `hostbridge` | PR #165 教训 2：严格执行能力白名单，阻断 local_git/docker_ops 等未声明能力逃逸：服务端与 ello-node 双向校验 host.exec.* 方法所需的 capability，未显式声明并授予的能力一律拒绝 | `python/packages/ello/src/ello/services/host_bridge/registry.py`, `python/packages/ello/src/ello/services/host_bridge/router.py` |
| `SEC-011` | `M2-A` | `hostbridge_lesson_3_forbid_local_admin_host_id_hijack` | `hostbridge` | PR #165 教训 3：严禁远端节点劫持 local_admin 或其他设备的 host_id：host_id 必须与认证主体 device_id 绑定或服务端派生，拒绝任何节点抢注 local_admin 保留 ID 或覆盖他人活跃租约 | `python/packages/ello/src/ello/services/host_bridge/bridge.py`, `python/packages/ello/src/ello/services/host_bridge/registry.py` |
| `SEC-012` | `M2-A` | `hostbridge_lesson_4_no_resolve_junction_bypass` | `hostbridge` | PR #165 教训 4：远端文件/产物读写严禁单纯 resolve() 放行 NTFS Junction 穿透：ello-node 文件读写同样走 os.Root + os.Lstat 重解析点校验，拒绝目录联接点越界读取宿主机敏感文件 | `python/packages/ello/src/ello/services/workspace/_paths.py`, `python/packages/ello/src/ello/services/host_bridge/bridge.py` |
| `SEC-013` | `M2-A` | `hostbridge_lesson_5_route_level_50mb_artifact_upload` | `hostbridge` | PR #165 教训 5：50MB 产物上传采用路由级限流与流式直通，不放宽全局 BodyLimit：全局 BodyLimit 保持紧缩默认上限，仅对指定产物上传路由显式放行至 50MB 流式落盘 | `python/packages/ello/src/ello/middleware/body_limit.py`, `python/packages/ello/src/ello/services/host_bridge/bridge.py` |
| `SEC-014` | `M2-A` | `hostbridge_lesson_6_stop_reconnect_on_4401_4403` | `hostbridge` | PR #165 教训 6：节点收到 WS 4401/4403 吊销或鉴权失败后立即停止重连：ello-node 收到 4401（设备吊销）或 4403（角色/权限拒绝）时立刻终止指数退避重连并明确报错退出 | `python/packages/ello/src/ello/services/realtime/ws.py`, `python/packages/ello/src/ello/services/host_bridge/bridge.py` |
| `SEC-015` | `M2-A` | `hostbridge_lesson_7_lease_epoch_and_idempotent_replay` | `hostbridge` | PR #165 教训 7：lease_epoch 严格单调防脑裂 + 断线重连幂等回放保护：每次重连递增 lease_epoch，旧连接迟到响应与心跳一律丢弃；远端执行请求携带幂等键防重放重复副作用 | `python/packages/ello/src/ello/services/host_bridge/registry.py`, `python/packages/ello/src/ello/services/host_bridge/bridge.py` |
