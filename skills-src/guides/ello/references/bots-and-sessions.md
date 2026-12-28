# Bots & Sessions Reference

Manage Bot definitions, `SOUL.md` personas, and session lifecycles across host shells and Agent Runs.

## 1. Inspect Identity & List Bots

```sh
ello whoami
ello bot list --limit 50 --fields id,name,role,default_harness_id
ello bot list --all-peers
```

- Always run `ello bot list` (or `--all-peers` for paired servers with `freshness` metadata) before delegating or claiming a peer Bot does not exist.
- Alias `ello bots` works identically to `ello bot`.
- Bot display names are plain strings without a leading `@` prefix.
- Default `--limit` is `50` (max `200`). Use `--folder-id <id>` and `--cursor <c>` to paginate.

## 2. Create or Propose a Bot

<!-- capability: bot-session -->
Inside an Agent Run, **never** create a Bot silently. Always pass `--offer` so Ello renders an inline confirmation card for the owner (omitting `--offer` exits `5` with `common.conflict`):

```sh
ello bot create --offer \
  --name 'qa-reviewer' \
  --role 'Independent verification engineer' \
  --harness agy --effort medium --perm accept_edits \
  --soul-file '/tmp/qa-soul.md'
```

- Track pending or resolved proposals with `ello approvals list --kind bot_offer --state all` or `ello approvals show <offer_id>`.
<!-- /capability -->

<!-- capability: host-admin -->
In a standalone host shell, `ello bot create` creates the Bot directly via `POST /v1/bots` (or pass `--offer` to emit a card):

```sh
ello bot create --name 'qa-reviewer' --role 'Verification engineer' --harness native --perm accept_edits
ello bot delete qa-reviewer --mode archive --yes
```

- **Deletion guardrails**: `ello bot delete <id_or_name>` is host-only (exit `3` in Agent Runs) and requires `--yes` (exit `5` without it). Default `--mode` is `archive`; `--mode hard` supports `--reassign-to <bot>` or `--allow-orphan-archive`.
<!-- /capability -->

- Defaults on `ello bot create`: `--harness` (`native|claude|codex|agy`, alias `--engine`), `--effort` (`low|medium|high|xhigh|max`), `--perm` (`inherit|ask|accept_edits|smart_auto|full_access`), repeatable `--project <id>` and `--connector <id>`.

## 3. Read & Propose `SOUL.md` Edits

Never edit `SOUL.md` directly on disk — always inspect via CLI and propose changes for owner approval:

```sh
ello bot soul show
ello bot soul show --bot developer
```

<!-- capability: bot-session -->
```sh
ello bot soul propose-edit --content-file '/tmp/new-soul.md' --reason 'Document new release checklist'
ello bot soul propose-edit --content-file '/tmp/new-soul.md' --reason 'Update rules' --wait --timeout 300
```

- Prefer `--content-file` over inline `--content` for multiline Markdown.
- `--timeout` (default `300s`, range `1–3600`) takes effect only with `--wait`.
<!-- /capability -->

## 4. Inspect Sessions & Delegations

```sh
ello session show
ello session show sess_01ABC
ello session delegations sess_01ABC
```

- Inside an Agent Run, `ello session show` and `ello session delegations` default to the active `ELLO_SESSION_ID`.
- Alias `ello sessions` works identically to `ello session`.

<!-- capability: host-admin -->
## 5. Host Session Lifecycle & Live Streaming

These session management subcommands are **host-only** (Agent Runs receive exit `3` `auth.host_token_required`):

```sh
# List sessions (defaults: --limit 50, excludes archived unless --include-archived)
ello session list --bot developer --live --fields id,title,kind,status

# Open a new session bound to a Bot and optional project/worktree/harness/model
ello session new --bot developer --title 'Fix auth race' --worktree wt_01ABC --idempotency-key 'sess-new-1'

# Send a message with busy-session delivery behavior: steer | queue | interrupt
ello session send sess_01ABC --body-file '/tmp/prompt.md' --behavior steer --idempotency-key 'msg-1'

# Stream a turn end-to-end (connects SSE :connected BEFORE POST so frame 1 is never lost)
ello session send sess_01ABC --body 'Summarize test results' --stream --timeout 120

# Attach to an existing session SSE stream (resume with --after <last_event_id>)
ello session stream sess_01ABC --after 42 --timeout 60

# Stop an active run cleanly
ello session stop sess_01ABC
```

- **Guardrails**:
  - `ello session send --stream` emits NDJSON frames and exits `0` on terminal `completed`, or `1` on `failed` / `cancelled` / unexpected EOF (with `--after <seq>` resume hint on `stderr`).
  - Always pass `--idempotency-key` on `session new` and `session send` when retrying after transient errors.
  - Validate mutations offline first with `--dry-run`.
<!-- /capability -->
