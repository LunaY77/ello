# Bots, Introspection, Diagnostics, Work Items, and Owner Decisions

Use this reference for active-run introspection (`whoami`, `session show`), environment diagnostics (`doctor`, `config check`, `devices`), Bot inspection and creation proposals (`bot list`, `bot create --offer`, `bot offer status`), cross-Bot Work Item lifecycle and sharing (`items`), and Work-Item-backed owner decision prompts (`ask`, `ask list`).

---

## 1. Agent Introspection (`ello whoami`, `ello session show`)

Both commands require **Internal Agent Bridge** credentials and are read-only.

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

## 3. Bots (`ello bot`)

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

**Hard rule — never create Bots silently**: Direct Bot creation from the CLI is forbidden. Omitting `--offer` always fails with `OFFER_REQUIRED` (exit code `2`). Bot `--name` must also omit any leading `@` prefix. Tool disable flags (`--no-web`, `--no-browser`, `--no-terminal`) and `--tool` allowlists are strictly respected across all engines, including `agy` (when no tool flags are passed, `web`, `browser`, and `terminal` default to enabled). The offer card explicitly displays requested `--connector` permissions, and upon owner approval the server atomically creates the Bot and wakes the originating session if idle.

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
| `--tool` | `[]` | Repeatable allowlist (`web`, `browser`, `terminal`). Specifying any `--tool` disables unlisted tools |
| `--no-web` | `false` | Disable web search capability |
| `--no-browser` | `false` | Disable embedded browser capability |
| `--no-terminal` | `false` | Disable terminal command capability |
| `--connector` | `[]` | Repeatable authorized connector ID |

### `ello bot offer status <offer_id>` (Internal Agent Bridge)

Check the resolution state of a previously emitted Bot creation offer card (`pending`, `accepted`, `created`, or `dismissed`), including `created_bot_id`, `created_bot_name`, `proposal.connector_ids`, `offered_at`, and `resolved_at`. Scoped to the proposer Bot or originating session.

```bash
ello bot offer status '<offer_id>' [--json|--text]
```

---

## 4. Work Items (`ello items`)

`ello items list|show|create|update|done` are **Dual-Mode** (Internal Agent Bridge when configured, otherwise Public Control-Plane); `ello items share` requires the **Internal Agent Bridge**.

- **Valid statuses**: `planned`, `in_progress`, `needs_you`, `waiting`, `done`, `cancelled`
- **Valid priorities**: `p0`, `p1`, `p2`, `p3`

### `ello items list`

```bash
ello items list [--status in_progress] [--parent '<item_id>'] [--root-only] [--q '<keyword>'] [--cursor '<cursor>'] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--status` | `""` | Filter by status (`planned\|in_progress\|needs_you\|waiting\|done\|cancelled`) |
| `--parent` | `""` | Filter by parent Work Item ID |
| `--root-only` | `false` | Return only top-level Work Items |
| `--q` | `""` | Keyword search query |
| `--cursor` | `""` | Pagination cursor |
| `--limit` | `50` | Maximum items to return (`1`–`200`) |

### `ello items show <item_id>`

Inspect metadata, revision, owner, `active_ask`, dependencies (`blocked_by_item_ids`), and `waiting_note`.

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
| `--depends-on` | `[]` | Repeatable prerequisite Work Item ID |

### `ello items update <item_id>`

Update fields or status on an existing Work Item.

**Auto-fetched revision & `needs_you` guard**: If `--expected-revision` is omitted (or `<= 0`), `ello` automatically fetches the item's current revision before issuing the update. Pass `--expected-revision <n>` explicitly whenever you need strict optimistic concurrency protection against concurrent edits. Passing `--status needs_you` to `ello items update` is rejected locally by the CLI (`INVALID_ARGS`, exit code `2`); always invoke `ello ask --item '<item_id>'` to ask the owner a question and transition the item to `needs_you`.

```bash
ello items update '<item_id>' \
  --status waiting \
  --waiting-note 'Waiting on PR #284 CI checks' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--expected-revision` | `0` | Optional expected revision (`>= 1` for strict optimistic lock; auto-fetched if omitted or `<= 0`) |
| `--status` | `""` | Target status (`planned\|in_progress\|waiting\|done\|cancelled`; `needs_you` is rejected locally — use `ello ask --item`) |
| `--owner` | `""` | New owner Bot ID or name |
| `--title` | `""` | Updated title |
| `--description` | `""` | Updated description |
| `--done-means` | `""` | Updated completion criteria |
| `--waiting-note` | `""` | Waiting reason note |
| `--priority` | `""` | `p0`, `p1`, `p2`, `p3` |

### `ello items share <item_id>` (Internal Agent Bridge)

Grant another Bot explicit read or write visibility to a Work Item owned or writable by the caller (in addition to automatic read visibility for Swarm tasks linked via `--work-item`).

```bash
ello items share '<item_id>' --with '<bot_id_or_name>' [--access read|write] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--with` | `""` | **Required.** Target Bot ID or name |
| `--access` | `read` | Access level: `read` (`show`/`list` only) or `write` (`update`/comments/links) |

### `ello items done <item_id>`

Shortcut to mark a Work Item `done` (enforcing the 5 completion gates, including zero unresolved asks/approvals and completed/cancelled prerequisites). Auto-fetches the current revision if `--expected-revision` is omitted (when provided, `--expected-revision` must be `>= 1`).

```bash
ello items done '<item_id>' [--expected-revision 3] --json
```

---

## 5. Owner Decision Prompts (`ello ask`, `ello ask list`)

Requires **Internal Agent Bridge**. Every `Needs you` question in Ello lives on a real Work Item timeline (`ItemDetailView` ask card + sticky bottom `Replying to` bar):

- **Bind or auto-create a Work Item (`--item`)**: Pass `--item '<item_id>'` to post the question onto an existing Work Item (atomically superseding any prior unanswered question on that item and setting its status to `needs_you`). If `--item` is omitted, the server atomically creates a new `needs_you` Work Item owned by the current Bot and session, returning `work_item_id`, `comment_id`, and `inbox_item_id`.
- **Preset options or open-ended input**: Pass repeatable `--option` flags (and optional `--recommended`) for structured choices, or omit `--option` for an open-ended free-text question.
- **Automatic resume**: When the owner answers the question, the server atomically records the reply comment, transitions the Work Item back to `in_progress`, and wakes the caller (inline via `--wait`, or asynchronously on the session if `--wait` was not set or timed out).

```bash
ello ask \
  --item '<item_id>' \
  --question 'Which release target should this PR merge into?' \
  --option 'dev' \
  --option 'release/v0.2' \
  --recommended 'dev' \
  --note 'All regression checks are green on dev.' \
  --wait \
  --timeout 300 \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--item` | `""` | Target Work Item ID to attach the ask to (auto-creates a new `needs_you` Work Item if omitted) |
| `--question`, `-q` | `""` | **Required.** Clear decision question for the owner |
| `--option` | `[]` | Repeatable candidate choice option (omit for open-ended free-text questions) |
| `--recommended` | `""` | Recommended choice; when `--option` is provided, must match one option exactly |
| `--note` | `""` | Concise context note supporting the decision |
| `--wait` | `false` | Release the engine concurrency slot and wait on the hot path until the owner answers or timeout expires |
| `--timeout` | `300` | Wait timeout in seconds (`1`–`3600`); only takes effect when combined with `--wait` |

### `ello ask list`

List pending or historical `choice` decision prompts scoped to the current session/Bot (`inbox_item_id`, `work_item_id`, `comment_id`, `state`, `question`, `options`, `recommended`, `choice`, `created_at`, `resolved_at`).

```bash
ello ask list [--state pending|all] [--cursor '<cursor>'] [--limit 50] [--json|--text]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--state` | `pending` | Filter decision prompts: `pending` or `all` |
| `--cursor` | `""` | Pagination cursor |
| `--limit` | `50` | Maximum decision prompts to return (`1`–`200`) |

### Recommended Pattern: Work Item + Owner Decision

1. Create and track the deliverable in `in_progress` with `ello items create` (`<item_id>`).
2. When blocked on an owner decision, run `ello ask --item '<item_id>' --question '...' [--option '...' --recommended '...'] [--wait] --json`. The item automatically enters `needs_you` and returns to `in_progress` once the owner answers.
3. Complete the deliverable and close it with `ello items done '<item_id>' --json`.
