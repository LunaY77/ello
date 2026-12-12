# Multi-bot mail, items, and handover

Multi-bot mail, items, and handover lets multiple bots on different engines (`agy`, `claude` `zai/glm-5.4[1m]`, and `native`) exchange structured `ello mail` messages, track work items through status transitions in the Bot Inspector and Mission Control, and hand an active conversation from one bot or engine to another with preserved context.

## Sub-features

- `mail-cross-engine` sends and replies to inter-bot mail from live engine runs (specifically including `agy` running `ello mail send` and `ello mail reply`), persists threads in SQLite `bot_messages`, and shows incoming wakes in the desktop UI.
- `items-lifecycle` creates work items, displays them in `[data-testid="items-panel"]` and `#/mission-control` (`[data-testid="mission-control-page"]`), and drives status transitions across `planned`, `in_progress`, `needs_you`, `waiting`, `done`, and `cancelled`.
- `handover-linked-and-inplace` hands a live session to another bot or engine via top-bar linked handover (`[data-testid="handoff-trigger"]`) or sidebar in-place handover (**移交给 Bot…** / **Hand to bot…**) and proves the receiving engine recalls prior context via AI Echo Proof.

## How to get to it (user POV)

- Create a second bot from `+` (`[data-testid="sidebar-add-menu"]`) -> **新建 Bot** (`[data-testid="sidebar-menu-new-bot"]`).
- Inspect delegation rows (`[data-testid="delegation-stream-row"]` and `[data-testid="delegation-receipt"]`) and mailbox wake inputs (`[data-testid="user-message"]` starting with `[mail:<kind>] from=@<handle> msg_id=<bmsg_id>`) inline inside a session transcript.
- View a bot's active work items in the right inspector **主页** tab (`[data-testid="inspector-tab-home"]` -> `[data-testid="items-panel"]`), or open global Mission Control from the left rail **待办** / **Inbox** icon (`[data-testid="rail-tasks"]`, route `#/mission-control`).
- Open an item detail drawer by clicking `[data-work-item-id="<itemId>"]` or `div[data-slot="mc-row"][data-item-id="<itemId>"]`, then change status via `[data-testid="item-status-trigger"]` -> `[data-testid="item-status-menu"]`.
- Trigger session handover from the active session header **移交** / **Hand off** button (`[data-testid="handoff-trigger"]`), or right-click / click `⋯` on a non-Home session row (`[data-slot="session-row"]`) and choose **移交给 Bot…** / **Hand to bot…**.

## Driving it with control-ello

Preconditions:

- `control-ello.mjs launch` and `control-ello.mjs doctor` exited `0` (confirming both `claude` `zai/glm-5.4[1m]` and `agy` report `healthy: true`).
- Create two bots with `full_access` permission mode and `ello-swarm` enabled: `sender-agy` on **Antigravity** (`agy`) and `receiver-claude` on **Claude Code** (`zai/glm-5.4[1m]`).

- **Cross-engine `ello mail send` and `ello mail reply` (`mail-cross-engine`).** Open `sender-agy`'s chat and send `Use ello mail send to send "@receiver-claude" a message containing exact token MAIL-OUT-5921 and tell me the message id returned by the CLI.`. Wait for completion and confirm:
	1. `sender-agy`'s assistant reply prints the `bmsg_...` ID returned by `ello mail send`.
	2. SQLite `bot_messages` contains a row with `from_bot_id` = `sender-agy`, `to_bot_id` = `receiver-claude`, and `payload_json` containing `MAIL-OUT-5921`.
	3. Because `ello mail send` defaults to `--wake`, `receiver-claude`'s session wakes (`trigger_kind == "mailbox_wake"` in `runs`). Switch to `receiver-claude` (or prompt `receiver-claude` if `--no-wake` was used) to run `Check ello mail inbox and reply to the message from @sender-agy using ello mail reply with exact token MAIL-ACK-8412, repeating the sender token you received.`. Confirm `receiver-claude` echoes `MAIL-OUT-5921`, SQLite `bot_messages` records a second row with `kind == "reply"`, matching `thread_id`, `reply_to_msg_id == "<first bmsg_id>"`, and `MAIL-ACK-8412`, and capture screenshots of both transcripts.
- **Work items creation and status transitions (`items-lifecycle`).** Have a running bot create an item with nonce title `Audit release gate ITEM-4309` (using `ello items` if present in the branch under test, or the injected Agent Bridge `POST $ELLO_BRIDGE_URL/internal/v1/items` with `Authorization: Bearer $ELLO_RUN_TOKEN` and body `{"title":"Audit release gate ITEM-4309","status":"planned","owner_bot_id":"<receiverBotId>"}`). Verify UI reflection and transitions across both views:
	1. Open `receiver-claude` and click `[data-testid="inspector-tab-home"]`; confirm `[data-testid="items-panel"]` renders `[data-work-item-id="<itemId>"]` with `ITEM-4309`.
	2. Click `[data-testid="rail-tasks"]` (`#/mission-control`), confirm `[data-testid="mission-control-page"]` lists `div[data-slot="mc-row"][data-item-id="<itemId>"]`, and click the row to open `[data-testid="item-detail-view"]`.
	3. Click `[data-testid="item-status-trigger"]`, select **进行中** / **In progress** in `[data-testid="item-status-menu"]`, then repeat to move through **待你处理** / **Needs you** and **已完成** / **Done**. Switch `[data-testid="mc-scope-toggle"]` from `Active` to `All` to confirm the completed item remains visible under `All`.
	4. Save screenshot `items-mission-control-done.png` and run `control-ello.mjs inspect` to confirm SQLite `work_items.status == "done"` and `closed_at IS NOT NULL`.
- **Session handover with AI Echo Proof (`handover-linked-and-inplace`).** In `receiver-claude`'s active session, establish context by sending `Remember handover secret token RELAY-9064 for the next engineer.` and wait for acknowledgement. Click `button[data-testid="handoff-trigger"]` in the session header to open `HandoffDialog` (`role="dialog"`). In `div[role="radiogroup"][aria-label="目标 Bot / 引擎" | "Target Bot / Harness"]`, click the radio option for `@sender-agy` (`agy`), choose strategy `recent_turns` (**摘要 + 最近轮次原文** / **Summary + recent turns**), enter `Continue the task and repeat the exact RELAY-* secret token from the handed-off conversation.` in the **交接说明（可选）** / **Handoff note (optional)** textarea, and click **开启关联会话** / **Start linked session**. Confirm:
	1. Navigation jumps to `#/s/<newSessionId>` and renders `[data-testid="handoff-origin-receipt"]`.
	2. `sender-agy` (`agy`) automatically receives the handoff note and replies with exact token `RELAY-9064` (AI Echo Proof across both bot and engine boundary).
	3. SQLite `sessions` shows `forked_from_session_id == "<sourceSid>"`, `bot_id == "<senderAgyId>"`, `harness_id == "agy"`, and `$ELLO_HOME/sessions/<newSessionId>.v4.jsonl` contains `system.notice` records for the handover context. Save screenshot `handover-linked-echo.png`.

## Gotchas

- **`ello items` CLI vs `/internal/v1/items` HTTP bridge.** On baseline `dev` (`eec6bc09`), `ello/cli/serve.py` registers `memory`, `ask`, `browser`, `swarm`, and `mail`, and does not register an `ello items` CLI subcommand; running bots reach items through `POST/GET/PATCH $ELLO_BRIDGE_URL/internal/v1/items` with `Authorization: Bearer $ELLO_RUN_TOKEN`. When verifying a branch that adds `ello items`, require the bot to invoke `ello items` directly without fallback; on branches without `ello items`, verify `/internal/v1/items` and record that `ello items` CLI is absent.
- **`AgyHarness` nested macOS Seatbelt conflict.** `AgyHarness` passes `--sandbox` unless the session runs in `full_access` mode (`--yolo`). Always launch isolated `ello serve` with `allow_full_access = true` (default in `control-ello.mjs launch`) and set test `agy` bots to `default_permission_mode: "full_access"` when running inside automated test runners.
- **Home session in-place handover restriction.** `POST /v1/sessions/{sid}/handover` accepts `HandoverRequest` (`{"target_bot_id": "<botId>", "harness_policy": "keep_current" | "switch_to_target_default", "handoff_strategy": "latest_status" | "recent_turns" | "full_transcript", "instruction": "...", "expected_revision": 1}`, with no `mode` field) and returns `409 HOME_SESSION_IMMUTABLE` on a `session_kind == "home"` session. Use top-bar linked handover (`[data-testid="handoff-trigger"]`, which forks a linked session via `POST /v1/sessions/{sid}/fork`) for Home sessions, and test in-place **移交给 Bot…** (`HandToBotDialog`, updating `[data-testid="session-owner-pill"]`) on a non-Home sub-session created via `[data-testid="space-add-draft-primary"]`.
- **Work item status state-machine constraint.** Once `work_items.status` reaches `done`, `_ALLOWED_STATUS_TRANSITIONS` permits reopening only to `in_progress` (transitioning `done` directly to `planned` or `waiting` returns `422`/`409`).
