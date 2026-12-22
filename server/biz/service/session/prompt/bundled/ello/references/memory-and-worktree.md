# Scoped Memory, Git Worktrees, and GitHub Connector & Audit

Use this reference to list, search, read, write, and delete two-tier Ello Memory (`ello memory`), manage isolated Git worktrees (`ello worktree`), and inspect/watch GitHub PRs and query per-Bot GitHub access policies and audit logs (`ello github`). For automated workflow management (`ello workflow`), see [references/workflows.md](workflows.md).

---

## 1. Two-Tier Scoped Memory (`ello memory`)

All `ello memory` commands require **Internal Agent Bridge** credentials.

- **Valid `--scope` values (strictly two-tier)**: `bot` (default, per-Bot durable memory) and `project` (shared repository conventions visible to Bots bound to that project). Passing `personal` is rejected by the server (`400 INVALID_REQUEST`); cross-Bot global user rules live in `RULES.md`.
- **Read-only `MEMORY.md` index**: `MEMORY.md` is a system-maintained read-only index automatically rebuilt from individual topic files. Always manage named topic files through `ello memory` rather than manually editing `MEMORY.md`.
- **Memory hygiene**: Store durable decisions, conventions, and verified facts — never bearer tokens, passwords, or transient task status (use `ello items` for task state). For multiline Markdown, prefer `--content-file <path>` or `--stdin` to avoid shell escaping errors.

### `ello memory list`

List memory topics available within a scope.

```bash
ello memory list [--scope bot|project] [--limit 50] [--cursor '<cursor>'] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--scope` | `bot` | `bot` or `project` |
| `--limit` | `50` | Maximum topics to return (`1`–`200`) |
| `--cursor` | `""` | Pagination cursor |

### `ello memory search`

Search memory topics by keyword. Pass either positional `[query]` or `--query`/`-q` (not both).

```bash
ello memory search 'worktree lease' --scope project --limit 10 --json
# Equivalent flag form:
ello memory search --query 'worktree lease' --scope project --limit 10 --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[query]` / `--query`, `-q` | `""` | **Required** (positional or flag, mutually exclusive). Search keywords |
| `--scope` | `bot` | `bot` or `project` |
| `--limit` | `10` | Maximum results to return (`1`–`50`) |

### `ello memory read`

Read a memory topic and its current revision. Pass either positional `[topic]` or `--topic`/`-t` (not both).

```bash
ello memory read 'release-process' --scope project --json
# Equivalent flag form:
ello memory read --topic 'release-process' --scope project --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[topic]` / `--topic`, `-t` | `""` | **Required** (positional or flag, mutually exclusive). Topic name |
| `--scope` | `bot` | `bot` or `project` |

### `ello memory write`

Create or update a memory topic with inline text, a local Markdown file, or standard input. When `--expected-revision` is omitted, the server handles revision retry automatically; pass `--expected-revision` explicitly for strict optimistic locking.

```bash
# Inline short note
ello memory write \
  --topic 'release-process' \
  --content 'All PRs target dev and require Conventional Commits.' \
  --expected-revision '<rev>' \
  --scope project \
  --json

# Multiline Markdown from file (no shell escaping needed)
ello memory write 'release-process' --content-file './notes.md' --scope project --json

# Multiline Markdown from stdin
cat './notes.md' | ello memory write --topic 'release-process' --stdin --scope bot --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[topic]` / `--topic`, `-t` | `""` | **Required** (positional or flag, mutually exclusive). Target topic name |
| `--content`, `-c` | `""` | Inline Markdown content (mutually exclusive with `--content-file` and `--stdin`) |
| `--content-file` | `""` | Local file path containing Markdown content |
| `--stdin` | `false` | Read Markdown content from standard input |
| `--expected-revision` | `""` | Optional expected revision for optimistic locking |
| `--scope` | `bot` | `bot` or `project` |

### `ello memory delete`

Delete a memory topic within `bot` or `project` scope, optionally guarded by `--expected-revision`.

```bash
ello memory delete 'obsolete-notes' [--scope bot|project] [--expected-revision '<rev>'] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[topic]` / `--topic`, `-t` | `""` | **Required** (positional or flag, mutually exclusive). Topic name to delete |
| `--expected-revision` | `""` | Optional expected revision for optimistic locking |
| `--scope` | `bot` | `bot` or `project` |

---

## 2. Isolated Git Worktrees (`ello worktree`)

### `ello worktree list` (Dual-Mode: Bridge or Public Control-Plane)

List project worktrees, branches, primary status, and lease ownership.

**Automatic project discovery (including unbound sessions)**:
- Inside a project-bound Agent run (`X-Ello-Project-Id` present), omitting `--project` lists that project's worktrees directly.
- Inside an **unbound** Agent run (no `X-Ello-Project-Id` header and no public host token), omitting `--project` automatically enumerates the Bot's visible associated projects via the internal bridge (`GET /internal/v1/projects`) and aggregates their worktrees — it never fails with `401 MISSING_AUTH`.
- In standalone host terminals without `--project`, `ello` queries `/v1/projects`, auto-selects when a single project exists, or returns structured `NO_PROJECTS` / `AMBIGUOUS_PROJECT` output listing available project IDs.

```bash
ello worktree list [--project '<project_id>'] [--hide-bot-workspaces] [--cursor '<cursor>'] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--project` | `""` | Project ID (auto-resolved from Run scope or associated projects when omitted) |
| `--hide-bot-workspaces` | `false` | Exclude dedicated Bot workspaces |
| `--cursor` | `""` | Pagination cursor |
| `--limit` | `50` | Maximum worktrees to return (`1`–`200`) |

### `ello worktree create` (Internal Agent Bridge)

Create an isolated Git worktree on a new branch and optionally acquire a lease immediately.

```bash
ello worktree create \
  --branch 'feat/my-change' \
  --base-branch 'dev' \
  --name 'my-change' \
  --lease-mode exclusive \
  --lease=true \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--branch` | `""` | **Required.** New Git branch name |
| `--project` | `""` | Project ID (defaults to active Run scope) |
| `--base-branch` | `""` | Base branch or Git ref |
| `--name` | `""` | Display name for the worktree |
| `--parent` | `""` | Parent worktree ID |
| `--lease-mode` | `exclusive` | `exclusive` or `shared_readonly` |
| `--lease` | `true` | Acquire a lease immediately upon creation |

### `ello worktree handover <worktree_id>` (Internal Agent Bridge)

Transfer worktree ownership to another Bot without interrupting active runs.

```bash
ello worktree handover '<worktree_id>' \
  --to '<target_bot_id>' \
  --instruction 'Run verification and open PR to dev.' \
  --harness-policy keep_current \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--to` | `""` | **Required.** Target Bot ID |
| `--instruction` | `""` | Handover instructions for the target Bot |
| `--harness-policy` | `keep_current` | `keep_current` or `switch_on_next_turn` |
| `--expected-revision` | `0` | Optional expected worktree revision (`>= 1` when specified) |

### `ello worktree release <worktree_id>` (Internal Agent Bridge)

Release the caller's worktree lease. **Important**: invoking `ello worktree release <worktree_id>` **without `--delete`** only releases the caller's lease and preserves the worktree directory and Git branch on disk; pass `--delete` explicitly to delete a clean non-primary worktree directory (and `--delete-branch` to also delete its local Git branch).

```bash
# Release lease only (keeps directory and branch intact):
ello worktree release '<worktree_id>' --json

# Release lease and remove clean non-primary directory (and optionally local branch):
ello worktree release '<worktree_id>' --delete [--delete-branch] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--delete` | `false` | Delete the clean non-primary worktree directory after releasing the lease (omitting `--delete` keeps directory and branch intact) |
| `--delete-branch` | `false` | Also delete the local Git branch when deleting the worktree (requires `--delete`) |

### Multi-Step Recipe: Isolated Worktree Lifecycle

1. Create an isolated branch worktree with an exclusive lease:
   ```bash
   ello worktree create --branch 'feat/my-task' --base-branch 'dev' --lease-mode exclusive --json
   ```
2. Hand over ownership to a reviewer Bot when ready, or release and clean up after merge:
   ```bash
   ello worktree handover '<worktree_id>' --to '<reviewer_bot_id>' --instruction 'Verify and review.' --json
   # Or release lease and remove clean non-primary worktree + branch:
   ello worktree release '<worktree_id>' --delete --delete-branch --json
   ```

---

## 3. GitHub Status, PR Watches, Per-Bot Policy, and Audit (`ello github`)

### Per-Bot Credential Access Policy & Audit Semantics

- **Per-Bot authorization (`all` / `allowlist`)**: Owners configure in `Settings -> Connectors -> GitHub` (or via host-only `ello github policy set`) whether host GitHub credentials are accessible to `all` Bots or restricted to an explicit `allowlist` of Bots.
- **Unauthorized calls fail closed**: When a Bot outside the active `allowlist` calls any GitHub bridge command (`status`, `pr-view`, `watch-pr`, `unwatch`), `ello-server` rejects the call with HTTP **`403 GITHUB_BOT_FORBIDDEN`** and records a `denied` row in `connector_audit_logs`.
- **`owner/repo#number` shorthand**: Both `pr-view` and `watch-pr` accept `owner/repo#number` (e.g. `LunaY77/ello#363`) as well as full GitHub PR URLs.

### `ello github status` (Internal Agent Bridge)

Check local `gh` authentication, token scopes, and API quota headroom.

```bash
ello github status [--require-workflow-scope] --json
```

- `--require-workflow-scope`: Verify GitHub `workflow` token scope is present.

### `ello github pr-view <owner/repo#n>` (Internal Agent Bridge)

Fetch a PR snapshot using conditional ETag caching to conserve GitHub API quota.

```bash
ello github pr-view 'owner/repo#284' [--host 'github.com'] [--refresh] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--host` | `github.com` | GitHub hostname |
| `--refresh` | `false` | Bypass ETag cache and force a fresh fetch |

### `ello github watch-pr <owner/repo#n>` (Internal Agent Bridge)

Register an event-driven one-shot PR watch (backed by GitHub webhooks or on-demand `ETag 304` polling in local `gh_cli` mode, waking back into the originating session) with bounded auto-fix attempts instead of polling in a shell loop.

```bash
ello github watch-pr 'owner/repo#284' \
  --bot 'lead' \
  --item '<item_id>' \
  --for '2h' \
  --max-fix 2 \
  --attempt 1 \
  --prompt 'Check CI and review status; report when ready to merge.' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--bot` | `""` | Target Bot ID or name to wake |
| `--item` | `""` | Associated Work Item ID |
| `--for` | `2h` | Watch duration (`1s` to `7d`, units `s`, `m`, `h`, `d`, e.g. `30m`, `2h`, `1d`) |
| `--max-fix` | `2` | Maximum automatic fix attempts (`0`–`10`) |
| `--attempt` | `1` | Current fix attempt index (`1`–`10`) |
| `--host` | `github.com` | GitHub hostname |
| `--prompt` | `""` | Custom wake-up prompt |

### `ello github unwatch <wait_id>` (Internal Agent Bridge)

Cancel a previously armed PR watch.

```bash
ello github unwatch '<wait_id>' --json
```

### `ello github audit` (Dual-Mode: Self-Scoped in Agent Runs, Global on Host)

Query persisted GitHub invocation audit records (`created_at`, `bot_name`/`bot_id`, `operation`, `target_ref`, `outcome`, `detail`). Inside a scoped Agent run, `ello github audit` queries the calling Bot's own audit records via the internal bridge (`--bot` is disallowed); with host public credentials, it queries all Bots with optional `--bot` filtering.

```bash
ello github audit [--outcome allowed|denied|error] [--bot '<id_or_name>'] [--cursor '<cursor>'] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--outcome` | `""` | Filter by outcome: `allowed`, `denied`, or `error` |
| `--bot` | `""` | Filter by Bot ID or name (host public token only) |
| `--cursor` | `""` | Pagination cursor |
| `--limit` | `50` | Maximum entries to return (`1`–`200`) |

### `ello github policy show|set` (Host Public Control-Plane ONLY)

Inspect or update the per-Bot GitHub credential access policy. Invoking these subcommands with an internal `ELLO_RUN_TOKEN` is blocked with `HOST_TOKEN_REQUIRED` (HTTP `403`).

```bash
ello github policy show --json
ello github policy set --mode allowlist --allow-bot 'lead' --allow-bot 'developer' --json
ello github policy set --mode all --json
```

| Flag (`policy set`) | Default | Description |
| --- | --- | --- |
| `--mode` | `""` | **Required.** Access policy mode: `all` or `allowlist` |
| `--allow-bot` | `[]` | Repeatable or comma-separated authorized Bot ID or name (used with `allowlist`) |

---

## 4. Automated Workflows (`ello workflow`)

Use the `ello workflow` command group (`constraints`, `list`, `show`, `create`, `update`, `enable`, `disable`, `run`, `runs`, `run-show`, `delete`). Inside an active Agent session it routes automatically over the Bot-scoped Internal Agent Bridge (`/internal/v1/workflows`, where `create` omits `--bot-id` and never reads host `api.token`); on standalone host terminals it routes over `/v1/workflows`. See [references/workflows.md](workflows.md) for Bot scope/ACL rules, `trigger_kind` vs `trigger_source` mapping, `delivery_reason` values (including normal `no_target` behavior), and the `900s` workflow safety guardrail.
