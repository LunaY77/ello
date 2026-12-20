# Scoped Memory, Git Worktrees, and GitHub PR Watches

Use this reference to search, read, and update two-tier Ello Memory (`ello memory`), manage isolated Git worktrees (`ello worktree`), inspect or watch GitHub PRs (`ello github`), and understand current workflow automation boundaries.

---

## 1. Two-Tier Scoped Memory (`ello memory`)

All `ello memory` commands require **Internal Agent Bridge** credentials.

- **Valid scopes (two-tier model)**: `bot` (default, per-Bot durable memory) and `project` (shared repository conventions visible to Bots bound to that project). Cross-Bot global user rules belong in `RULES.md` (there is no `personal` memory scope).
- **Read-only `MEMORY.md` index**: `MEMORY.md` is a system-maintained read-only index automatically rebuilt from individual topic files. Always read and write named topic files through `ello memory` rather than manually editing `MEMORY.md`.
- **Memory hygiene**: Store durable decisions, conventions, and verified facts — never bearer tokens, passwords, or transient task status (use `ello items` for task state). Read a topic before updating it and pass `--expected-revision` to prevent overwriting concurrent updates.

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

Create or update a memory topic with optional optimistic locking.

```bash
ello memory write \
  --topic 'release-process' \
  --content 'All PRs target dev and require Conventional Commits.' \
  --expected-revision '<rev>' \
  --scope project \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--topic`, `-t` | `""` | **Required.** Target memory topic name |
| `--content`, `-c` | `""` | **Required.** Markdown content to write |
| `--expected-revision` | `""` | Optional expected revision for optimistic locking |
| `--scope` | `bot` | `bot` or `project` |

---

## 2. Isolated Git Worktrees (`ello worktree`)

### `ello worktree list` (Dual-Mode: Bridge or Public Control-Plane)

List project worktrees, branches, primary status, and lease ownership.

**Single-project automatic fallback**: When `--project` is omitted (and no `X-Ello-Project-Id` scope header is set in the active run), `ello` queries `/v1/projects`. If exactly one project is registered, it selects that project automatically. If zero projects (`NO_PROJECTS`) or multiple projects (`AMBIGUOUS_PROJECT`) exist, it exits with a structured list of available project IDs and names so you can pass `--project <id>` explicitly.

```bash
ello worktree list [--project '<project_id>'] [--hide-bot-workspaces] [--cursor '<cursor>'] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--project` | `""` | Project ID (defaults to active Run scope or the sole registered project) |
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

Release the caller's worktree lease and optionally remove a clean non-primary worktree (and its local Git branch).

```bash
ello worktree release '<worktree_id>' [--delete] [--delete-branch] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--delete` | `false` | Delete the clean non-primary worktree after releasing lease |
| `--delete-branch` | `false` | Also delete the local Git branch when deleting the worktree |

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

## 3. GitHub Status & One-Shot PR Watches (`ello github`)

All `ello github` subcommands require **Internal Agent Bridge** credentials.

### `ello github status`

Check local `gh` authentication, token scopes, and API quota headroom.

```bash
ello github status [--require-workflow-scope] --json
```

- `--require-workflow-scope`: Verify GitHub `workflow` token scope is present.

### `ello github pr-view <owner/repo#n>`

Fetch a PR snapshot using conditional ETag caching to conserve GitHub API quota.

```bash
ello github pr-view 'owner/repo#284' [--host 'github.com'] [--refresh] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--host` | `github.com` | GitHub hostname |
| `--refresh` | `false` | Bypass ETag cache and force a fresh fetch |

### `ello github watch-pr <owner/repo#n>`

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

### `ello github unwatch <wait_id>`

Cancel a previously armed PR watch.

```bash
ello github unwatch '<wait_id>' --json
```

---

## 4. Workflow Automation (No `ello workflow` Subcommand Yet)

There is currently **no `ello workflow` (or `ello workflows`) CLI subcommand**. Invoking `ello workflow ...` returns `INVALID_ARGS` (exit code `2`) with a hint pointing callers to the supported surfaces:

- **HTTP control-plane API**: `/v1/workflows`
- **Ello desktop UI**: Workflow management panel (including the one-shot waiting tab)

Never invent `ello workflow` subcommands or flags when guiding users or automating tasks.
