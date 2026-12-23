# Bots, Introspection, Diagnostics, Work Items, and Owner Decisions

Use this reference for active-run introspection (`whoami`, `session show`), environment diagnostics (`doctor`, `config check`, `devices`), Bot inspection, offer management, `SOUL.md` diff proposals, and host-only Bot deletion (`bot`), cross-Bot Work Item lifecycle, comments, progress checkpoints, attachments, sharing, and deletion (`items`), and Work-Item-backed owner decision prompts (`ask`, `ask list`, `ask cancel`).

---

## 1. Agent Introspection, Session Listing & Live Delegations (`ello whoami`, `ello session show|list|delegations`)

`ello whoami` and `ello session show` require **Internal Agent Bridge** credentials and are read-only. `ello session list` (alias `ello sessions list`) and `ello session delegations` query the **Public Control-Plane** (`GET /v1/sessions`, `GET /v1/sessions/{sid}/delegations`).

### `ello whoami`

Inspect the current Bot identity, active session binding, run/Swarm context, control-plane URL, and materialized bundled skill path (`bundled_skill_path`).

```bash
ello whoami [--json|--text]
```

Returns `bot` (`id`, `name`, `role`, `default_harness_id`, `default_model`, `default_permission_mode`), `session` (`id`, `kind` — one of `home`, `project`, `delegation`, `workflow`, or `btw` — plus `title`, `project_id`, `worktree_id`, `worktree_path`, `branch`), `run_id`, `swarm_id`, `dispatch_id`, `ello_url`, and `bundled_skill_path`.

### `ello session show`

Inspect a full summary of the current session, including session category (`home` / `project` / `delegation` / `workflow` / `btw`), workspace/branch binding, active run state, pending approval/question counts, and linked Work Item counts.

```bash
ello session show [--json|--text]
```

### `ello session list` / `ello sessions list` (Public Control-Plane)

List control-plane sessions with owner Bot, originating Bot (`--from`), parent session (`--parent-session`), originating workflow (`--workflow`), live activity (`--live` / `--live=false`), title search, archival, and pagination filters. Returns `items` (including `active_run.current_activity`, `last_message_preview`, `origin_bot_id`/`origin_bot_name`, `origin_workflow_id`/`origin_workflow_name`, and `side_chats` with `status` and `has_active_run`), `total`, `next_cursor`, and `has_more`.

```bash
ello session list [--bot '<id|name>'] [--from '<bot id|name>'] [--parent-session '<sid>'] [--workflow '<wf_id>'] [--live|--live=false] [--q '<query>'] [--include-archived] [--limit 50] [--cursor '<cursor>'] [--json|--text]
ello sessions list --live --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--bot` | `""` | Filter by owner Bot ID or display name |
| `--from` | `""` | Filter by originating Bot ID or display name (`origin_bot_id`) |
| `--parent-session` | `""` | Filter by parent session ID (`parent_session_id`) |
| `--workflow` | `""` | Filter by originating workflow ID (`origin_workflow_id`) |
| `--live` | unset | Filter by unified live predicate (`--live` for active/pending/unmuted-unread; `--live=false` for the exact complement) |
| `--q` | `""` | Case-insensitive title substring filter |
| `--include-archived` | `false` | Include archived sessions |
| `--limit` | `50` | Maximum sessions to return (`1`–`200`) |
| `--cursor` | `""` | Keyset pagination cursor |

### `ello session delegations [session_id]` (Public Control-Plane)

Aggregate all live and recent child delegation sessions (`sessions.parent_session_id = sid`) and Swarm tasks (`swarm_tasks.coordinator_session_id = sid`) spawned from `session_id`, deduplicated by worker `session_id`. When `<session_id>` is omitted inside an active Run, `ello` automatically uses `ELLO_SESSION_ID` (or the active run auth file's `session_id`).

```bash
ello session delegations '<session_id>' [--json|--text]
# Inside an active run (defaults to ELLO_SESSION_ID):
ello session delegations --json
```

Each item in `items` returns `id`, `session_id`, `task_id`, `bot_id`, `bot_name`, `bot_avatar_ref`, `origin_bot_name`, `title`, `status` (`needs_you` | `running` | `failed` | `completed`), `current_activity` (secret-redacted in-memory live phrase), `started_at`, `elapsed_seconds`, `branch`, `sub_worker_count` (recursive active sub-delegation count), `brief`, and `pending_decision` (`inbox_item_id`, `ask_id`, `question`, `options`, `args_hash`, `revision`).

---

## 2. Diagnostics, Config, and Paired Devices

All commands in this section talk to local configuration or the **Public Control-Plane**.

### `ello version`

Print CLI version metadata (`binary`, `version`).

```bash
ello version --json
```

### `ello config check`

Validate endpoint URL safety, data directory safety, token presence, and optional `/healthz` reachability.

```bash
ello config check [--ping] --json
```

- `--ping`: Probe control-plane `/healthz` and report `server_reachable` and `server_version`.

### `ello doctor`

Run all local diagnostics (`data_dir`, `endpoint`, `token`, `server`, `internal_bridge`, `git`). Exits with code `1` if any check fails.

```bash
ello doctor --json
```

### `ello devices`

Inspect or revoke paired devices via the live control-plane API (for offline SQLite maintenance, use `ello-server devices ... --offline`).

```bash
ello devices list [--all] [--include-revoked] --json
ello devices revoke '<device_id>' --json
```

- `--all` / `--include-revoked`: Include already-revoked devices in `devices list`.

> **Token hygiene note**: `ello token [--data-dir <dir>]` exists for local diagnostic tooling, but Agents must **never** print or relay bearer tokens in chat replies, logs, commits, or memory.

---

## 3. Bots, Offers, and `SOUL.md` Proposals (`ello bot`)

### `ello bot list` (Dual-Mode: Bridge or Public Control-Plane)

List registered Bots, optionally filtered by folder. Inside an active Bot run (when Agent Bridge credentials are present), `ello bot list` automatically calls the read-only bridge endpoint (`GET /internal/v1/bots`); in standalone human terminals it falls back to the Public Control-Plane.

```bash
ello bot list [--folder-id '<folder_id>'] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--folder-id` | `""` | Filter Bots by folder ID |
| `--limit` | `50` | Maximum Bots to return (`1`–`200`) |

### `ello bot create --offer` (Internal Agent Bridge)

Propose a new Bot to the user via an interactive confirmation card in the active session.

**Hard rule — never create Bots silently**: Direct Bot creation from the CLI is forbidden. Omitting `--offer` always fails with `OFFER_REQUIRED` (exit code `2`). Bot `--name` must also omit any leading `@` prefix. Every Bot has full built-in tool capabilities governed by its permission mode (`--perm`) and authorized projects/connectors (there are no per-Bot web/browser/terminal toggle flags). The offer card explicitly displays requested `--connector` permissions, and upon owner approval the server atomically creates the Bot and wakes the originating session if idle (without injecting redundant status messages into `ello mail inbox`).

```bash
ello bot create --offer \
  --name 'qa-helper' \
  --role 'Verify UI flows and report regressions' \
  --engine claude \
  --effort medium \
  --perm accept_edits \
  --project '<project_id>' \
  --connector '<connector_id>' \
  --json
```

| Flag | Default | Allowed Values / Notes |
| --- | --- | --- |
| `--offer` | `false` | **Required.** Emits a user-confirmation Bot creation offer card |
| `--name` | `""` | **Required.** Unique Bot name without `@` prefix |
| `--role` | `""` | One-line responsibility summary |
| `--soul` | `""` | Initial `SOUL.md` instructions |
| `--avatar` | `""` | Preset avatar reference (e.g. `preset:shiba`) |
| `--engine` | `""` | `native`, `claude`, `codex`, `agy` |
| `--model` | `""` | Default model identifier |
| `--effort` | `medium` | `low`, `medium`, `high`, `xhigh`, `max` |
| `--fast` | `false` | Enable fast mode on supported engine models |
| `--perm` | `accept_edits` | `inherit`, `ask`, `accept_edits`, `smart_auto`, `full_access` |
| `--project` | `[]` | Repeatable associated project ID or name |
| `--connector` | `[]` | Repeatable authorized connector ID |

### `ello bot offer status|list|cancel` (Internal Agent Bridge)

Inspect, list, or cancel inline Bot creation offer cards scoped to the proposer Bot or originating session.

```bash
# Check one offer's resolution state (pending | created | dismissed | cancelled)
ello bot offer status '<offer_id>' [--json|--text]

# List offers in the active session
ello bot offer list [--status pending|created|dismissed|cancelled|all] [--limit 50] [--json|--text]

# Cancel a still-pending offer
ello bot offer cancel '<offer_id>' [--reason 'Superseded by updated role'] [--json|--text]
```

| Subcommand & Flag | Default | Description |
| --- | --- | --- |
| `status <offer_id>` | — | Returns `status`, `created_bot_id`, `created_bot_name`, `proposal.connector_ids`, `offered_at`, `resolved_at` |
| `list --status` | `""` | Optional filter: `pending`, `created`, `dismissed`, `cancelled`, or `all` |
| `list --limit` | `50` | Maximum offers to return (`1`–`200`) |
| `cancel <offer_id> --reason` | `""` | Optional cancellation reason recorded on the offer |

### `ello bot soul show|propose-edit` (Internal Agent Bridge)

Inspect the calling Bot's `SOUL.md` and propose persona edits via a human-approved Unified Diff card.

**Hard rule — never edit `SOUL.md` directly on disk**: Bots must **never** overwrite `$ELLO_HOME/bots/<bot_id>/SOUL.md` via shell or file tools. Always read the current file with `ello bot soul show`, prepare the complete proposed content, and submit it with `ello bot soul propose-edit`. The server generates a standard Unified Diff (`+added / -removed`), posts an inline `kind="soul_edit"` approval card in the active session, and atomically writes `SOUL.md` (with `base_sha256` optimistic concurrency check) only after the owner clicks Approve. Passing content identical to the current `SOUL.md` is rejected with `422 VALIDATION_ERROR`.

```bash
# 1. Read current SOUL.md content, SHA-256 digest, and revision
ello bot soul show --json

# 2. Propose an updated SOUL.md from a file (or inline --content) for owner diff approval
ello bot soul propose-edit \
  --content-file './proposed-soul.md' \
  --reason 'Add release checklist and PR scope boundaries' \
  --wait \
  --timeout 300 \
  --json
```

| Flag (`propose-edit`) | Default | Description |
| --- | --- | --- |
| `--content` | `""` | Proposed full `SOUL.md` Markdown content (mutually exclusive with `--content-file`) |
| `--content-file` | `""` | Local file containing the proposed full `SOUL.md` content (preferred for multiline Markdown) |
| `--reason` | `""` | Concise rationale displayed on the inline Diff approval card |
| `--wait` | `false` | Release the engine concurrency slot and wait until the owner approves/rejects or timeout expires |
| `--timeout` | `300` | Wait timeout in seconds (`1`–`3600`); only takes effect when combined with `--wait` |

### `ello bot delete <id_or_name>` (Host Public Control-Plane ONLY)

Archive or hard-delete a Bot. **Host control-plane credentials only**: invoking `ello bot delete` inside an Agent run with `ELLO_RUN_TOKEN` (and without a host public API token) is always blocked with `HOST_TOKEN_REQUIRED` (HTTP `403` on the control plane).

```bash
ello bot delete '<id_or_name>' --yes [--mode archive|hard] [--reassign-to '<target_bot>'] [--allow-orphan-archive] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--yes` | `false` | **Required.** Explicit confirmation flag |
| `--mode` | `archive` | `archive` or `hard` |
| `--reassign-to` | `""` | Target Bot ID or name for hard-delete asset reassignment |
| `--allow-orphan-archive` | `false` | Allow archiving orphaned sessions during hard delete |

---

## 4. Work Items (`ello items`)

- **Dual-Mode (Bridge or Public Control-Plane)**: `list`, `show`, `create`, `update`, `done`, `comment`, `progress`, `attachment get`, `delete`
- **Internal Agent Bridge Only**: `share`, `unshare`
- **Valid statuses**: `planned`, `in_progress`, `needs_you`, `waiting`, `done`, `cancelled`
- **Valid priorities**: `p0`, `p1`, `p2`, `p3`

### `ello items list`

```bash
ello items list [--status planned|in_progress|needs_you|waiting|done|cancelled] [--parent '<item_id>'] [--session '<sid>'] [--root-only] [--q '<keyword>'] [--cursor '<cursor>'] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--status` | `""` | Filter by status (`planned\|in_progress\|needs_you\|waiting\|done\|cancelled`) |
| `--parent` | `""` | Filter by parent Work Item ID |
| `--session` | `""` | Filter by bound or originating session ID (`session_id` or `source_session_id`) |
| `--root-only` | `false` | Return only top-level Work Items |
| `--q` | `""` | Keyword search query |
| `--cursor` | `""` | Pagination cursor |
| `--limit` | `50` | Maximum items to return (`1`–`200`) |

### `ello items show <item_id>`

Inspect metadata, revision, owner, `active_ask` (including `created_at`), `waiting_note`, `waiting_since`, `source` (`session_id`, `node_id`, `seq`, `run_id`, `reachable`), `swarm_id` (resolved from linked Swarm tasks/dispatches), children, comments (each carrying optional `source` when anchored to a session timeline node), links, and dependency fields.

**Exact JSON dependency key names**: `ello items show <item_id> --json` returns **`dependencies`** (upstream prerequisite records containing `depends_on_item_id`, `title`, and `status`, **not** `depends_on`), **`dependents`** (reverse downstream items blocked by this item, each with `item_id`, `title`, and `status`), and **`blocked_by_item_ids`** (currently open upstream blocker IDs). In `--text` output, `BLOCKS`, `SWARM_ID`, `SOURCE`, and `WAITING_SINCE` rows appear whenever present.

```bash
ello items show '<item_id>' --json
```

### `ello items create`

Create a Work Item and optionally bind an owner, project, worktree, Swarm task, or prerequisites.

**Hard rule — no orphan `needs_you` items**: Passing `--status needs_you` to `ello items create` is rejected locally by the CLI (`INVALID_ARGS`, exit code `2`). Create the item as `planned` or `in_progress` first, then attach an interactive owner question via `ello ask --item '<item_id>'` (or call `ello ask` directly to auto-create the Work Item).

```bash
ello items create \
  --title 'Harden CLI path validation' \
  --done-means 'All pathguard tests pass on macOS and Windows' \
  --owner 'developer' \
  --priority p1 \
  --status in_progress \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--title` | `""` | **Required.** Work Item title |
| `--description` | `""` | Detailed description |
| `--done-means` | `""` | Explicit completion criteria |
| `--owner` | `""` | Owner Bot ID or name |
| `--parent` | `""` | Parent Work Item ID |
| `--project` | `""` | Associated project ID |
| `--worktree` | `""` | Associated worktree ID |
| `--swarm-task` | `""` | Associated Swarm task ID |
| `--priority` | `p2` | `p0`, `p1`, `p2`, `p3` |
| `--status` | `planned` | `planned`, `in_progress`, `waiting`, `done`, `cancelled` (`needs_you` is forbidden) |
| `--depends-on` | `[]` | Repeatable or comma-separated prerequisite Work Item ID |

### `ello items update <item_id>`

Update fields or status on an existing Work Item.

**Optional `--expected-revision`, dependency gate, & `needs_you` guard**: `--expected-revision` is optional. When omitted (or `<= 0`), `ello` fetches the current revision automatically and delegates atomic CAS retry on concurrent conflicts; pass `--expected-revision <n>` (`>= 1`) explicitly whenever you need strict optimistic concurrency rejection. Moving an item to `--status in_progress` is allowed even while upstream prerequisites are still open so preparatory work can proceed; the dependency completion gate is enforced when transitioning to `done` (via `ello items done` or `--status done`). Passing `--status needs_you` is rejected locally (`INVALID_ARGS`, exit code `2`); always invoke `ello ask --item '<item_id>'` instead.

```bash
ello items update '<item_id>' \
  --status waiting \
  --waiting-note 'Waiting on PR #284 CI checks' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--expected-revision` | `0` | Optional expected revision (`>= 1` for strict optimistic lock; auto-resolved if omitted) |
| `--status` | `""` | Target status (`planned\|in_progress\|waiting\|done\|cancelled`; `needs_you` is rejected — use `ello ask --item`) |
| `--owner` | `""` | New owner Bot ID or name |
| `--title` | `""` | Updated title |
| `--description` | `""` | Updated description |
| `--done-means` | `""` | Updated completion criteria |
| `--waiting-note` | `""` | Waiting reason note |
| `--priority` | `""` | `p0`, `p1`, `p2`, `p3` |

### `ello items comment <item_id>`

Append a timeline comment (and optional attachment URIs) to a Work Item without incrementing `work_items.revision`.

```bash
ello items comment '<item_id>' --body 'Verified local tests pass.' --json
# Or read multiline Markdown from a local file:
ello items comment '<item_id>' --body-file './report.md' --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--body` | `""` | Comment text (mutually exclusive with `--body-file`) |
| `--body-file` | `""` | Path to local file containing comment text |
| `--attachment` | `[]` | Repeatable or comma-separated attachment URI reference |

### `ello items progress <item_id>`

Record a structured `[progress: N%]` checkpoint comment (`0`–`100`) on a Work Item.

```bash
ello items progress '<item_id>' --percent 60 --note 'Backend routes green; running UI verification' --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--percent` | `-1` | **Required.** Integer progress percentage (`0`–`100`) |
| `--note` | `""` | Optional checkpoint summary |

### `ello items attachment get <item_id_or_url> [attachment_id]`

Download a Work Item comment attachment (image or file) safely to a local file with strict path/symlink guards. Accepts either `<item_id> <attachment_id>`, `<item_id>/<attachment_id>`, or an attachment URI such as `/v1/items/<item_id>/attachments/<attachment_id>`.

```bash
ello items attachment get '<item_id>' '<attachment_id>' --out './downloaded.png' --json
# Or pass the attachment URI directly:
ello items attachment get '/v1/items/<item_id>/attachments/<attachment_id>' --out './downloaded.png' --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--out`, `-o` | `""` | **Required.** Destination local file path |

### `ello items share <item_id>` & `ello items unshare <item_id>` (Internal Agent Bridge)

Grant or revoke another Bot's visibility to a Work Item owned or writable by the caller (in addition to automatic read visibility for Swarm tasks linked via `--work-item`).

```bash
ello items share '<item_id>' --with '<bot_id_or_name>' [--access read|write] --json
ello items unshare '<item_id>' --with '<bot_id_or_name>' --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--with` | `""` | **Required.** Target Bot ID or name |
| `--access` (`share` only) | `read` | Access level: `read` (`show`/`list` only) or `write` (`update`/comments/links) |

### `ello items delete <item_id>`

Delete a Work Item.

**Strict Agent ownership boundary**: Inside an Internal Agent Bridge run, a Bot may **only delete Work Items it originated itself (`origin_bot_id == self`)**. Attempting to delete a human-created Work Item or another Bot's Work Item always returns HTTP **`403`** (`WORK_ITEM_SCOPE_FORBIDDEN`). The `--force` flag is restricted to human operators on the public control plane.

```bash
ello items delete '<item_id>' --json
```

### `ello items done <item_id>`

Shortcut to mark a Work Item `done` (enforcing the 5 completion gates, including zero unresolved asks/approvals and completed/cancelled prerequisites). Auto-fetches the current revision if `--expected-revision` is omitted (`>= 1` when provided). On the public control plane, human operators may pass `--force --reason '<why>'` to override closing gates (rejected on the internal bridge).

```bash
ello items done '<item_id>' [--expected-revision 3] --json
```

---

## 5. Owner Decision Prompts (`ello ask`, `ello ask list`, `ello ask cancel`)

Requires **Internal Agent Bridge**. Every `Needs you` question in Ello lives on a real Work Item timeline (`ItemDetailView` ask card + sticky bottom `Replying to` bar):

- **Bind or auto-create a Work Item (`--item`)**: Pass `--item '<item_id>'` to post the question onto an existing Work Item (atomically superseding any prior unanswered question on that item and setting its status to `needs_you`). If `--item` is omitted, the server atomically creates a new `needs_you` Work Item owned by the current Bot and session, returning `work_item_id`, `comment_id`, and `inbox_item_id`.
- **Preset options, multi-select, or open-ended input**: When using `--option`, provide **at least 2 unique non-empty options** (optionally formatted as `'label | description'`, and optional `--recommended` matching an option label or 1-based index). Pass `--multi` to allow the owner to select multiple choices on the ask card. Omit `--option` for an open-ended free-text or attachment question.
- **Automatic resume and `--wait` timeout semantics**: When `--wait` is set, the server releases the caller's concurrency slot while awaiting the owner's reply. If the owner answers before `--timeout`, `ello ask` returns immediately on the hot path; if `--timeout` expires first, `ello ask` returns `status: "timeout"` and keeps the ask pending by default (so a later owner reply wakes the session on the cold path), unless `--cancel-on-timeout` is passed to automatically cancel the unanswered ask upon timeout.

```bash
ello ask \
  --item '<item_id>' \
  --question 'Which release target should this PR merge into?' \
  --option 'dev | Integration branch for next release' \
  --option 'release/v0.2 | Maintenance branch' \
  --recommended 'dev' \
  --note 'All regression checks are green on dev.' \
  --wait \
  --timeout 300 \
  --json

# Multi-select ask with auto-cancel if the wait window expires:
ello ask \
  --item '<item_id>' \
  --question 'Which verification targets should run before release?' \
  --option 'macOS | Run Darwin CI and live check' \
  --option 'Windows | Run Windows CI' \
  --option 'Electron | Run desktop smoke check' \
  --multi \
  --wait \
  --timeout 180 \
  --cancel-on-timeout \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--item` | `""` | Target Work Item ID to attach the ask to (auto-creates a new `needs_you` Work Item if omitted) |
| `--question`, `-q` | `""` | **Required.** Clear decision question for the owner |
| `--option` | `[]` | Repeatable candidate choice (`>= 2` unique non-empty items when specified; supports `'label \| description'`); omit for open-ended questions |
| `--multi` | `false` | Allow selecting multiple options (requires `--option`) |
| `--recommended` | `""` | Recommended choice label or 1-based index (`1`, `2`, ...); requires `--option` |
| `--note` | `""` | Concise context note supporting the decision |
| `--wait` | `false` | Release the engine concurrency slot and wait on the hot path until the owner answers or timeout expires (`status: "timeout"`) |
| `--timeout` | `300` | Wait timeout in seconds (`1`–`3600`); only takes effect when combined with `--wait` |
| `--cancel-on-timeout` | `false` | Automatically cancel the pending ask card if `--wait` times out (requires `--wait`) |

### `ello ask list`

List decision prompts scoped to the current session/Bot (`inbox_item_id`, `work_item_id`, `comment_id`, `state`, `question`, `options`, `recommended`, `choice`, `created_at`, `resolved_at`).

```bash
ello ask list [--state pending|resolved|ignored|superseded|all] [--cursor '<cursor>'] [--limit 50] [--json|--text]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--state` | `pending` | Filter prompts: `pending`, `resolved`, `ignored`, `superseded`, or `all` |
| `--cursor` | `""` | Pagination cursor |
| `--limit` | `50` | Maximum decision prompts to return (`1`–`200`) |

### `ello ask cancel <inbox_item_id>`

Cancel a still-pending `Needs you` ask card created by the caller Bot when the question is no longer relevant.

```bash
ello ask cancel '<inb_...>' [--reason 'Resolved automatically after rebase'] [--json|--text]
```

| Flag | Default | Description |
| --- | --- | --- |
| `<inbox_item_id>` | — | **Required positional argument.** Pending Inbox ask ID (`inb_...`) |
| `--reason` | `""` | Optional cancellation reason |

### Recommended Pattern: Work Item + Owner Decision

1. Create and track the deliverable in `in_progress` with `ello items create` (`<item_id>`).
2. Post concise progress checkpoints (`ello items progress` / `ello items comment`) as milestones complete.
3. When blocked on an owner decision, run `ello ask --item '<item_id>' --question '...' [--option '...' --option '...' --recommended '...'] [--wait] --json`. The item automatically enters `needs_you` and returns to `in_progress` once the owner answers (or call `ello ask cancel '<inb_...>'` if the block clears on its own).
4. Complete the deliverable and close it with `ello items done '<item_id>' --json`.
