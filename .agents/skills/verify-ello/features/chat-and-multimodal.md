# Chat & Multimodal — Cheatsheet & Gotchas

## Stable Selectors

| Target | Selector |
| :--- | :--- |
| Create first / new Bot | `[data-testid="home-create-first-bot"]`, `[data-testid="sidebar-add-menu"]` -> `[data-testid="sidebar-menu-new-bot"]` |
| Add & bind Git repo | `[data-testid="composer-add-project"]`, `#ap-path`, `#ap-name`; `[data-testid="composer-worktree-trigger"]` -> `button[data-worktree-id]` |
| Model & permission pickers | `[data-testid="model-picker-trigger"]` -> `[role="menuitemradio"][data-model-id="kimi-code-cn/k3[1m]"]` (`kimi-code-cn/k3.1-pro[1m]` / fallback `zai/glm-5.4[1m]`); `[data-testid="permission-trigger"]` -> `[role="menuitemradio"][data-perm-mode="full_access"]` |
| Composer & image upload | `[data-testid="composer-editor"]`, `input[type="file"][data-testid="composer-file"]`, `[data-testid="composer-attachments-strip"]`, `button[data-action-mode="send" \| "stop"]` |
| Web annotation bar | `[data-testid="browser-inspect-btn"]`, `[data-testid="composer-browser-comments-bar"]` |
| Transcript & traces | `div[role="log"]`, `[data-testid="user-message"]`, `div[data-draft][aria-busy="true"]`, `[data-testid="streaming-tool-trace"]`, `[data-testid="process-trace"]`, `[data-testid="run-error-card"]`, `code[data-testid="run-error-code"]` |
| Per-turn files & inline Diff | `[data-testid="changed-files-card"]`, `[data-testid="changed-file-row"]`, `[data-testid="changed-file-patch-toggle"]`, `[data-testid="changed-file-patch-panel"]`, `[data-testid="diff-view"]` |
| TurnRail & hover summary | `[data-testid="turn-rail"]`, `[data-testid="turn-rail-tick-<idx>"]` (`data-active="true"`), `[data-testid="turn-rail-preview-card"]`, `[data-testid="turn-rail-assistant-summary"]` |
| Engine brand SVGs | `[data-harness-icon="claude"]`, `[data-harness-icon="codex"]`, `[data-harness-icon="agy"]` |

## Gotchas

- **Model priority**: Use `kimi-code-cn/k3[1m]` for simple echo checks, `kimi-code-cn/k3.1-pro[1m]` for multi-step tasks, and fall back to `zai/glm-5.4[1m]` only on Kimi quota exhaustion (`native`: `auto/kimi-k3` / `auto/kimi-k3.1-pro`). Always match by `[data-model-id="..."]` instead of display text.
- **Empty workspace disables composer**: When `bots.length === 0`, `<fieldset disabled>` locks `[data-testid="composer-add-project"]`. Create the first Bot before registering `sampleRepoDir`.
- **Home session cannot bind worktree**: `session_kind == "home"` always runs in `$ELLO_HOME/bots/<bot_id>/workspace`. Bind `worktree_id` on a fresh `draft` sub-session before sending the first message (or via `POST /v1/sessions`).
- **Draft permission defaults to `accept_edits`**: Explicitly pick `[data-perm-mode="full_access"]` on new draft sub-sessions before unattended file/tool runs.
- **Per-turn `changed_files` snapshot**: All four engines persist `RunEndedData.changed_files` inside `.v4.jsonl` `run.ended` (filtering failed/denied edits). Sibling sessions on the same worktree must render `0` `[data-testid="changed-files-card"]`.
- **Stop guard & optimistic concurrency**: `STOP_GUARD_WINDOW_MS` ignores stop clicks in the first `280ms`; `PATCH /v1/{bots,sessions,projects}/*` requires matching `expected_revision`.
