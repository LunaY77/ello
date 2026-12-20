# Peer Bot Mail and Multi-Bot Swarm

Use this reference for persistent peer-to-peer Bot messaging (`ello mail`) and multi-Bot task orchestration with fencing tokens and independent verification (`ello swarm`). All commands in this guide require **Internal Agent Bridge** credentials.

---

## 1. Peer Bot Mailbox (`ello mail`)

### Wake-Up & Session Routing Semantics

- **`status` NEVER wakes the recipient**: `ello mail send --kind status` (the default kind) is always stored as `silent_persisted` and **never wakes** the target Bot session, even though `--wake` defaults to `true`.
- **Use actionable kinds to wake a peer**: Pass `--kind handoff`, `--kind task`, or `--kind question` (or use `ello mail ask`) when the recipient must act or answer. Pass `--wake=false` on non-status kinds to persist a message without scheduling a wake-up.
- **Isolated delegation session routing (including `--to <self>`)**: Passing a Bot name or `bot_id` in `--to` — including your own Bot (`--to '<self>'`) — resolves inside the active Swarm scope and **implicitly creates (or reuses within that Swarm) an isolated `delegation` session** separate from the Bot's Home session, inheriting the caller's project/worktree context. To deliver directly to an existing session without creating a new delegation session, pass an explicit `sess_...` ID in `--to` (must be unbound or in the same Swarm scope), or answer an incoming message with `ello mail reply --to-msg '<msg_id>' --body '...'`.
- **Avoid chatter loops**: Record routine progress on Work Items (`ello items update`) rather than waking peers with status mail. When replying via `ello mail reply`, answer only what was asked — do not send acknowledgement-only replies.

### `ello mail send`

Send a persistent mailbox message to a peer Bot by name, `bot_id`, or `session_id`.

```bash
ello mail send \
  --to 'reviewer' \
  --kind handoff \
  --body 'PR #284 is ready for verification on branch feat/284-official-ello-skill.' \
  --payload-json '{"pr":284,"branch":"feat/284-official-ello-skill"}' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--to` | `""` | **Required.** Target Bot name, `bot_id`, or `session_id` |
| `--body` | `""` | Message body text |
| `--kind` | `status` | `task`, `question`, `reply`, `broadcast`, `handoff`, `status` |
| `--payload-json` | `""` | Optional JSON object metadata payload |
| `--swarm-id` | `""` | Optional Swarm ID scope |
| `--thread-id` | `""` | Optional discussion thread ID |
| `--worktree-id` | `""` | Optional worktree scope |
| `--wake` | `true` | Schedule wake-up of target session (always ignored for `--kind status`) |

### `ello mail ask`

Ask a peer Bot a question with optional hot-path waiting (`--wait` releases the caller's concurrency slot while waiting so peer Bots never deadlock on engine slot caps). If a mutual wait cycle (`A -> B -> A`) is detected, the server automatically downgrades to `cold_fallback` to prevent deadlocks.

```bash
ello mail ask \
  --to 'researcher' \
  --question 'Which branch holds the latest CLI ergonomics fixes?' \
  --wait \
  --timeout 180 \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--to` | `""` | **Required.** Target Bot name, `bot_id`, or `session_id` |
| `--question` | `""` | **Required.** Question text |
| `--wait` | `false` | Wait for the peer's reply on the hot path |
| `--timeout` | `180` | Hot-path wait timeout in seconds (`1`–`3600`); only takes effect when combined with `--wait` |
| `--payload-json` | `""` | Optional JSON object context payload |
| `--swarm-id` | `""` | Optional Swarm ID |
| `--thread-id` | `""` | Optional discussion thread ID |
| `--worktree-id` | `""` | Optional worktree scope |

### `ello mail inbox`

Read pending mailbox messages for the current Bot session.

```bash
ello mail inbox [--swarm-id '<swarm_id>'] [--consume] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--swarm-id` | `""` | Filter messages by Swarm ID |
| `--consume` | `false` | Atomically mark returned messages as consumed |
| `--limit` | `50` | Maximum messages to return (`1`–`200`) |

### `ello mail reply`

Reply to an incoming mailbox message (`bmsg_...`) and resume any waiting peer.

```bash
ello mail reply \
  --to-msg 'bmsg_01...' \
  --body 'Latest CLI changes are on fix/279-cli-security-ergonomics.' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--to-msg` | `""` | **Required.** Original message ID (`bmsg_...`) |
| `--body` | `""` | **Required.** Reply text |
| `--payload-json` | `""` | Optional JSON object payload |
| `--swarm-id` | `""` | Optional Swarm ID verification |

### Multi-Step Recipe: Handoff & Reply

1. Hand off work and wake the peer's scoped delegation session:
   ```bash
   ello mail send --to 'reviewer' --kind handoff --body 'Review branch feat/306 and report findings.' --json
   ```
2. On the recipient side, consume queued messages and answer directly to the originating message ID:
   ```bash
   ello mail inbox --consume --json
   ello mail reply --to-msg 'bmsg_01...' --body 'Approved: all checks passed.' --json
   ```
3. To spin up an isolated self-delegated worker session under your own Bot identity without polluting your Home chat:
   ```bash
   ello mail send --to '<your-bot-name>' --kind task --body 'Audit docs in an isolated delegation session.' --json
   ```

---

## 2. Multi-Bot Swarm (`ello swarm`)

Swarm tracks tasks (`stask_...`) with monotonic fencing tokens (`dispatch_id`) so reassigned or stale workers cannot overwrite newer attempts, advances ready DAG downstream tasks automatically, wakes the Coordinator upon settlement, and supports structured verification receipts (`vrc_...`).

### `ello swarm spawn`

Dispatch a single task or fan out a batch from `stdin`.

**Single dispatch:**

```bash
ello swarm spawn \
  --to 'developer' \
  --title 'Write official ello skill references' \
  --spec-json '{"issue":284,"scope":"skills/ello/**"}' \
  --work-item '<item_id>' \
  --worktree-id '<worktree_id>' \
  --json
```

**Batch fan-out via JSONL (`--stdin-jsonl`):**

Each non-empty line is a JSON object with `to` (or inherited from `--to`), `title`, and optional `spec` / `work_item_id` / `worktree_id`.

```bash
printf '%s\n' \
  '{"to":"developer","title":"Audit cli/commands"}' \
  '{"to":"reviewer","title":"Verify skills/ello"}' \
  | ello swarm spawn --stdin-jsonl --json
```

**Batch fan-out via plain lines (`--stdin-lines`):**

Requires `--to`. Each non-empty line replaces `{item}` in `--title-template` and is injected as `"item"` into the merged `--spec-json`.

```bash
printf 'bots-and-items\nmail-and-swarm\n' \
  | ello swarm spawn --stdin-lines --to 'developer' --title-template 'Review {item}' --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--to` | `""` | Target Bot name, `bot_id`, or `session_id` (required for single dispatch and `--stdin-lines`; optional default for `--stdin-jsonl`) |
| `--title` | `""` | Task title (required for single dispatch) |
| `--swarm-id` | `""` | Optional Swarm ID |
| `--spec-json` | `""` | Optional JSON object task specification |
| `--work-item`, `--work-item-id` | `""` | Optional linked Work Item ID |
| `--worktree-id` | `""` | Optional linked Worktree ID |
| `--stdin-jsonl` | `false` | Read JSONL task objects from stdin (mutually exclusive with `--stdin-lines`) |
| `--stdin-lines` | `false` | Read plain lines from stdin and fan out to `--to` |
| `--title-template` | `{item}` | Title template for `--stdin-lines` |
| `--dispatch-run` | `true` | Immediately schedule dispatched task runs |

### `ello swarm status`

Query Swarm tasks, active dispatches, target blocking diagnostics (`waiting_for_user`, `pending_approvals`), and aggregate counts.

```bash
ello swarm status [--swarm-id '<swarm_id>'] [--status pending|running|blocked|completed|failed|cancelled] [--limit 100] --json
```

- `--limit`: `1`–`200` (default `100`).

### `ello swarm reassign`

Atomically reassign a task to a new Bot with a fresh fencing `dispatch_id`, invalidating stale dispatches.

```bash
ello swarm reassign \
  --task 'stask_01...' \
  --to 'developer-2' \
  --reason 'Previous worker timed out' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--task` | `""` | **Required.** Target task ID (`stask_...`) |
| `--to` | `""` | **Required.** New assignee Bot name, `bot_id`, or `session_id` |
| `--swarm-id` | `""` | Optional Swarm ID verification |
| `--worktree-id` | `""` | Optional worktree ID override |
| `--reason` | `""` | Reassignment reason |
| `--dispatch-run` | `true` | Immediately schedule the new assignee run |

### `ello swarm submit`

Submit a structured JSON `HandoffPayload` file (`<= 4 KB`, regular JSON object file) for deterministic verification and receipt generation (`vrc_...`).

```bash
ello swarm submit \
  --task 'stask_01...' \
  --dispatch '<dispatch_id>' \
  --handoff-file './handoff.json' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--task` | `""` | **Required.** Target task ID (`stask_...`) |
| `--handoff-file` | `""` | **Required.** Path to JSON object file (`<= 4 KB`) |
| `--dispatch` | `""` | Fencing dispatch token (falls back to `ELLO_DISPATCH_ID`) |
| `--swarm-id` | `""` | Optional Swarm ID verification |

### `ello swarm review`

Record an independent reviewer's verdict against a verification receipt (`vrc_...`).

```bash
ello swarm review \
  --task 'stask_01...' \
  --receipt 'vrc_01...' \
  --verdict approved \
  --notes 'All CLI flags verified against source.' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--task` | `""` | **Required.** Target task ID (`stask_...`) |
| `--receipt` | `""` | **Required.** Verification receipt ID (`vrc_...`) |
| `--verdict` | `""` | **Required.** `approved` or `changes_requested` |
| `--notes` | `""` | Optional review notes |

### `ello swarm complete`

Report task progress or final outcome using the authoritative dispatch fencing token.

```bash
ello swarm complete \
  --task 'stask_01...' \
  --dispatch '<dispatch_id>' \
  --status completed \
  --summary 'Docs added and verified via npx skills add --list.' \
  --result-json '{"files":5}' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--task` | `""` | **Required.** Target task ID (`stask_...`) |
| `--dispatch` | `""` | Fencing dispatch token (falls back to `ELLO_DISPATCH_ID`) |
| `--status` | `completed` | `completed`, `failed`, `blocked`, `running` |
| `--result-json` | `""` | Optional structured JSON object result |
| `--summary` | `""` | Optional concise summary |
| `--swarm-id` | `""` | Optional Swarm ID verification |
