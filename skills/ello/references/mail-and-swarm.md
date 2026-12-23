# Peer Bot Mail and Multi-Bot Swarm

Use this reference for persistent peer-to-peer Bot messaging (`ello mail`) and multi-Bot task orchestration with fencing tokens, deterministic verification, independent review wakeups, task cancellation, and orphan recovery (`ello swarm`). All commands in this guide require **Internal Agent Bridge** credentials.

---

## 1. Peer Bot Mailbox (`ello mail`)

### Wake-Up, Silent Status, Live Steer, and Three-Stage Delivery Semantics

- **`status` and `--wake=false` NEVER wake or spawn ghost sessions**: `ello mail send --kind status` (the default kind) — as well as any `--wake=false` send — is always stored as `silent_persisted`, **never wakes** the target Bot, and **never creates an empty ghost delegation sub-session** when addressing a Bot by name or `bot_id`.
- **Three-stage delivery state machine (`pending -> queued -> consumed`)**:
  - **`pending`**: Persisted in `bot_messages`, not yet queued or injected into a Run (`queued_at == null`, `delivered_at == null`).
  - **`queued`**: Target session was busy on a non-preemptible step, so the wake sits in `run_queue_items` (`queued_at != null`, `delivered_at == null`, `delivery_state: "queued"`, `queued_reason: "session_busy"`, `queue_item_id: "rq_..."`). It is **not** marked `consumed` prematurely and remains visible in `ello mail inbox` (default `--include-queued=true`).
  - **`consumed`**: Actually dispatched into a new Run, delivered via safe-boundary live steer (`LiveSteer`), consumed inline by a waiting `ello swarm wait` caller, or explicitly acknowledged via `ello mail inbox --consume` / `--mark-consumed` (`delivered_at != null`, `consumed_at != null`). If you manually read & mark a `queued` message consumed via `ello mail inbox --consume`, `ello-server` automatically cancels the superseded `run_queue_item` so you are not woken a second time after your turn ends.
- **Safe-boundary live steer vs priority queueing**: On engines supporting non-destructive live steer (including long-lived `agy acp`), actionable `mailbox_wake` and `swarm_critical_wake` notifications can steer an active turn at a safe step boundary without killing background tasks or timers. Critical Swarm notifications (`awaiting_verification` review wakes, terminal task receipts, and `mail ask` replies) run at `PrioritySwarmCritical`, ahead of ordinary delegation mail.
- **Use actionable kinds to wake a peer**: Pass `--kind handoff`, `--kind task`, or `--kind question` (or use `ello mail ask`) when the recipient must act or answer.
- **Isolated delegation session routing (including `--to <self>`)**: Passing a Bot name or `bot_id` in `--to` for an actionable message — including your own Bot (`--to '<self>'`) — resolves inside the active Swarm scope and **creates (or reuses within that Swarm) an isolated `delegation` session** separate from the Bot's Home session, inheriting the caller's project/worktree context. To deliver directly to an existing session without creating a new delegation session, pass an explicit `sess_...` ID in `--to` (must be unbound or in the same Swarm scope), or answer an incoming message with `ello mail reply --to-msg '<msg_id>' --body '...'`.
- **Avoid chatter loops**: Record routine progress on Work Items (`ello items progress` / `ello items comment`) rather than sending status mail. When replying via `ello mail reply`, answer only what was asked — do not send acknowledgement-only replies.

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
| `--wake` | `true` | Schedule wake-up of target session (always ignored for `--kind status`; `--kind status --wake=false` silently persists with zero ghost session) |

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

Read unconsumed mailbox messages for the current Bot session, including messages currently queued behind a busy turn (`delivery_state: "queued"`, `queued_reason: "session_busy"`, `queue_item_id`, `queued_at`). Messages already dispatched/injected into a Run are marked `consumed` and will not reappear here. Calling `--consume` (or alias `--mark-consumed`) on queued messages also cancels their bound `run_queue_item` to avoid a duplicate post-turn wakeup.

```bash
ello mail inbox [--swarm-id '<swarm_id>'] [--include-queued] [--consume|--mark-consumed] [--limit 50] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--swarm-id` | `""` | Filter messages by Swarm ID |
| `--include-queued` | `true` | Include messages currently waiting in `run_queue_items` behind a busy turn (`--include-queued=false` returns strictly unqueued `pending` mail) |
| `--consume`, `--mark-consumed` | `false` | Atomically mark returned messages as consumed (and cancel superseded queued wake items) |
| `--limit` | `50` | Maximum messages to return (`1`–`200`) |

### `ello mail reply`

Reply to an incoming mailbox message (`bmsg_...`), atomically marking the original message consumed and resuming any waiting peer.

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
2. On the recipient side, check any unconsumed messages (if not already injected directly) and answer the originating message ID:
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

Swarm tracks tasks (`stask_...`) with monotonic fencing tokens (`dispatch_id`) so reassigned or stale workers cannot overwrite newer attempts, enforces workspace & schema preflight validation, advances ready DAG downstream tasks automatically, wakes the Coordinator immediately upon settlement or independent review entry (`awaiting_verification`), converges orphaned `running` tasks after server restarts into `failed` (with `ello swarm reassign` recovery guidance), and lets Coordinators cleanly cancel running or queued tasks (`ello swarm cancel`).

### Choosing Between Synchronous `ello swarm wait` and Asynchronous Parallel Fire-and-Wake

- **Single blocking task (`ello swarm spawn` + `ello swarm wait`)**: When you dispatch one task and need its verification receipt or terminal result in the same turn before moving on, call `ello swarm wait --task '<stask_id>' --until actionable --timeout 300 --json`. The server releases your LLM concurrency slot while waiting (for timeouts `>= 5s`), wakes you in milliseconds when the Worker submits/finishes, returns `active_receipt_id` and the exact `review_command`, and marks the coordinator wake mail consumed inline so no redundant cold wakeup fires afterward.
- **Parallel fan-out (`ello swarm spawn` batch + end turn)**: When dispatching multiple independent workers concurrently, fan them out and end your turn cleanly without blocking on a single task. Each worker completion or `awaiting_verification` entry wakes you automatically at `PrioritySwarmCritical` (via safe-boundary live steer on supported engines or priority queue when busy).
- **Avoid busy polling**: Never write `sleep` + `ello swarm status` loops; use `ello swarm wait` for single-task blocking waits or end your turn and let push wakeup drive the next step.

### Choosing `ello mail send --kind handoff` vs `ello swarm submit`

- Use **`ello mail send --kind handoff`** for free-form peer-to-peer responsibility transfer outside a Swarm verification gate (or to ping a teammate in a standalone delegation thread).
- Use **`ello swarm submit --task <stask_id> --handoff-file <path>`** when you are an assigned Swarm Worker delivering a Swarm task. It validates the `<= 4 KB` structured `HandoffPayload` under the active `dispatch_id` fence, runs the task's `VerificationPolicy` gate (if configured), persists a `vrc_...` receipt with execution `cwd` and `stdout_tail`/`stderr_tail`, and either completes the task or transitions it to `awaiting_verification` and wakes the Coordinator. If the task was spawned **without** a `VerificationPolicy`, `submit` (or `ello swarm complete`) completes the task directly.

### `ello swarm spawn`

Dispatch a single task or fan out a batch from `stdin`.

**Workspace preflight & `VerificationPolicy` contract**:
- If `--verification-policy` requires a workspace (`command`, `expected_outputs`, or `require_clean_git: true`) and neither `--worktree-id`, `--worktree-mode new_child`, nor the caller session binds a valid workspace directory, `ello swarm spawn` rejects the request immediately with HTTP **`422 VALIDATION_ERROR`** and a `usage_hint`.
- `VerificationPolicy.command` is executed as **direct `argv` without a shell** (shell operators such as `&&`, `||`, `|`, `;`, or redirects are rejected with `422` — run a script file or single test binary directly).
- `VerificationPolicy.expected_outputs` accepts workspace-relative file or non-empty directory paths (strictly blocking `..`, absolute paths, Windows drive-relative paths, NTFS ADS, reserved device names, and symlink escapes). Missing files or empty directories fail the deterministic gate automatically.
- Passing any unknown JSON field in `--verification-policy` returns HTTP **`422 VALIDATION_ERROR`** listing every legal field name (`command`, `expected_outputs`, `require_clean_git`, `require_independent_review`, `reviewer_bot_id`, `timeout_seconds`) and a `usage_hint`.
- Dispatched worker prompts explicitly include the resolved authorized writable workspace directory (`cwd`) and any required `expected_outputs`.

**Single dispatch (with deterministic verification + independent review):**

```bash
ello swarm spawn \
  --to 'developer' \
  --title 'Write official ello skill references' \
  --spec-json '{"scope":"skills/ello/**"}' \
  --work-item '<item_id>' \
  --worktree-mode new_child \
  --verification-policy '{"command":"go test ./biz/service/session/prompt/...","expected_outputs":["skills/ello/SKILL.md"],"timeout_seconds":300,"require_clean_git":true,"require_independent_review":true}' \
  --max-attempts 3 \
  --json
```

**Single dispatch (no `VerificationPolicy` — direct completion via `submit` or `complete`):**

```bash
ello swarm spawn \
  --to 'researcher' \
  --title 'Draft architecture comparison summary' \
  --json
```

**Batch fan-out via JSONL (`--stdin-jsonl`):**

Each non-empty line is a JSON object with `to` (or inherited from `--to`), `title`, and optional `spec` / `work_item_id` / `worktree_id` / `worktree_mode` / `depends_on_task_ids` / `verification_policy` / `max_attempts`.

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
| `--worktree-mode` | `""` | Worktree allocation mode: `new_child`, `existing_shared_readonly`, or `existing_exclusive` |
| `--depends-on` | `[]` | Comma-separated or repeated upstream Swarm task IDs (DAG gating) |
| `--verification-policy` | `""` | Optional JSON object (`command`, `expected_outputs`, `timeout_seconds`, `require_clean_git`, `require_independent_review`, `reviewer_bot_id`); omit for direct-complete tasks |
| `--max-attempts` | `0` | Maximum execution/verification attempts (`1`–`10`) |
| `--stdin-jsonl` | `false` | Read JSONL task objects from stdin (mutually exclusive with `--stdin-lines`) |
| `--stdin-lines` | `false` | Read plain lines from stdin and fan out to `--to` |
| `--title-template` | `{item}` | Title template for `--stdin-lines` |
| `--dispatch-run` | `true` | Immediately schedule dispatched task runs |

### `ello swarm status`

Query Swarm tasks, active dispatches, target blocking diagnostics (`waiting_for_user`, `pending_approvals`), live run state (`active_run_status` — accurately reports `"queued"` while waiting in `run_queue_items`, and is always cleared when a task is terminal or in `awaiting_verification`), pending review receipt (`active_receipt_id`, always pointing to the latest pending receipt including round 2+ resubmissions), coordinator wake delivery visibility (`coordinator_wake`: `{message_id, state: "none"|"pending"|"queued"|"delivered", queued_at, delivered_at}`), hydrated `verification_policy`, and aggregate counts. During status reconciliation and server startup, orphaned `running` tasks whose underlying run exited unexpectedly are automatically converged to `failed` with reassignment guidance.

```bash
ello swarm status [--swarm-id '<swarm_id>'] [--status pending|running|awaiting_verification|blocked|completed|failed|cancelled] [--limit 100] --json
```

- `--limit`: `1`–`200` (default `100`).
- **Parent-session delegation view (Public Control-Plane)**: To inspect all child delegation sessions and Swarm tasks spawned from a coordinator session in one deduplicated list (including live `current_activity`, recursive `sub_worker_count`, branch, elapsed seconds, and inline `pending_decision`), use `ello session delegations [session_id] --json` (defaults to `ELLO_SESSION_ID` inside a run; see [bots-and-items.md](bots-and-items.md)).

### `ello swarm wait`

Synchronously wait in the same turn until a Swarm task reaches an actionable, review-ready, or terminal state. For `--timeout >= 5`, `ello-server` temporarily releases your engine concurrency slot (`waiting_for_peer`) so workers can acquire slots without deadlocking and reacquires your slot before returning. Even when `--until awaiting_verification` is requested, if the task enters a terminal state (`completed`, `failed`, or `cancelled`), `ello swarm wait` returns immediately with `matched_until: false` (`wait_status: "terminal_exit"`) so you never hang on crashed or cancelled workers. When you are the task's Coordinator and woken inline, the server marks the wake notification `bot_message` consumed directly (`inline_consumed_message_id`) and skips scheduling a redundant cold wakeup.

```bash
ello swarm wait \
  --task 'stask_01...' \
  --until actionable \
  --timeout 300 \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--task` | `""` | **Required.** Target task ID (`stask_...`) |
| `--until` | `actionable` | Condition to wait for: `actionable` (`awaiting_verification` or any terminal state), `awaiting_verification` (with immediate `matched_until: false` exit on terminal state), or `terminal` (`completed` / `failed` / `cancelled`) |
| `--timeout` | `300` | Server-side wait timeout in seconds (`1`–`3600`; CLI HTTP client adds a `120s` transport/slot-reacquire buffer) |
| `--swarm-id` | `""` | Optional Swarm ID verification |

### `ello swarm reassign`

Atomically reassign a non-completed/non-cancelled task (including `failed` tasks after orphan recovery or circuit breaking) to a new or existing Bot with a fresh fencing `dispatch_id`, invalidating stale dispatches.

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

Submit a structured JSON `HandoffPayload` file (`<= 4 KB`, regular JSON object file) for deterministic verification and receipt generation (`vrc_...`). Unknown JSON keys return HTTP `422 VALIDATION_ERROR` listing every legal field name (`base_sha`, `branch`, `changed_files`, `detail_session_ref`, `dispatch_id`, `head_sha`, `schema_version`, `summary`, `task_id`, `unresolved_risks`, `verification_receipt_id`, `worktree_id`). Receipts record the execution `cwd` alongside bounded `stdout_tail` and `stderr_tail` (while `failure_summary` stays concise at `<= 1000` runes).

When `require_independent_review` is `true` and the deterministic gate passes, the task enters `awaiting_verification` and immediately sends a structured wakeup mail to the Coordinator containing `task_id`, `dispatch_id`, `verification_receipt_id`, `handoff.summary`, previous round `changes_requested` notes (on resubmissions), and the exact executable `ello swarm review` command.

**Example `handoff.json`:**

```json
{
  "schema_version": "1.0",
  "task_id": "stask_01...",
  "dispatch_id": "sdsp_01...",
  "summary": "Implemented lifecycle recovery and synced docs",
  "changed_files": [{"path": "server/biz/service/orchestrate/swarm/lifecycle.go", "added": 120, "removed": 0}],
  "unresolved_risks": []
}
```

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

Report task progress or final outcome using the authoritative dispatch fencing token (for tasks without a `VerificationPolicy`, or for intermediate `--status running` / `blocked` / `failed` updates). Final completion receipts injected into the Coordinator session are automatically marked `consumed`.

```bash
ello swarm complete \
  --task 'stask_01...' \
  --dispatch '<dispatch_id>' \
  --status completed \
  --summary 'Docs synced and verified.' \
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

### `ello swarm cancel`

Cancel a non-terminal Swarm task as its Coordinator (`coordinator_session_id`, `origin_bot_id`, or ancestor Coordinator in the same Swarm). Atomically transitions the task and active dispatch to `cancelled`, stops any active worker run or queued turn (releasing occupied execution slots), frees held worktree leases, clears `active_run_status`, and returns `{ok, task_id, dispatch_id, status: "cancelled", run_cancelled, reason}`. Assigned workers and out-of-swarm callers are rejected with `403 SWARM_SCOPE_FORBIDDEN`; already-terminal tasks return `409 SWARM_INVALID_STATE`.

```bash
ello swarm cancel \
  --task 'stask_01...' \
  --reason 'Superseded by updated plan' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--task` | `""` | **Required.** Target task ID (`stask_...`) |
| `--reason` | `""` | Optional cancellation reason |
| `--swarm-id` | `""` | Optional Swarm ID verification |
