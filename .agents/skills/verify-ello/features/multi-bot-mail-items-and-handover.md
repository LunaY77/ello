# Multi-Bot Mail, Items & Handover — Cheatsheet & Gotchas

## Stable Selectors

| Target | Selector |
| :--- | :--- |
| Transcript mail / delegation | `[data-testid="delegation-stream-row"]`, `[data-testid="delegation-receipt"]`, `[data-testid="user-message"]` |
| Bot Inspector Items | `[data-testid="inspector-tab-home"]` -> `[data-testid="items-panel"]`, `[data-work-item-id="<itemId>"]` |
| Mission Control | `[data-testid="rail-tasks"]` (`#/mission-control`), `[data-testid="mission-control-page"]`, `div[data-slot="mc-row"][data-item-id="<itemId>"]`, `[data-testid="mc-scope-toggle"]` |
| Item detail & status | `[data-testid="item-detail-view"]`, `[data-testid="item-status-trigger"]` -> `[data-testid="item-status-menu"]` |
| Session handover | `[data-testid="handoff-trigger"]`, `div[role="dialog"]`, `div[role="radiogroup"]`, `[data-testid="handoff-origin-receipt"]`, `[data-slot="session-row"]` |

## Gotchas

- **Model priority**: Multi-bot orchestration & handover tests use `kimi-code-cn/k3.1-pro[1m]` (simple acks `kimi-code-cn/k3[1m]`; fallback `zai/glm-5.4[1m]` on quota exhaustion; Native `auto/kimi-k3.1-pro` / `auto/kimi-k3`).
- **`HandoverHarnessPolicy` enum**: `POST /v1/sessions/{sid}/handover` accepts `harness_policy` in `"keep_current" | "switch_on_next_turn" | "fork_new_session"` (and `handoff_strategy` in `"latest_status" | "recent_turns" | "full_transcript"`). Verify both target session auto-kickoff (even with empty note) and persisted `system.notice` (`handoff.sent` / `handoff.received`) in `.v4.jsonl`.
- **`AGY` Seatbelt sandbox**: Keep `allow_full_access = true` on isolated `ello serve` and `default_permission_mode: "full_access"` on test `agy` bots so `agy` runs with `--yolo` instead of nested Seatbelt failures.
- **Work item status transitions**: Reopening a `done` item only transitions to `in_progress` (jumping `done` -> `planned` / `waiting` returns `409`/`422`).
- **SQLite verification tables**: Inspect `bot_messages` (`thread_id`, `reply_to_msg_id`, `kind`), `work_items` (`status`, `closed_at`), and `runs` (`trigger_kind == "mailbox_wake"`).
