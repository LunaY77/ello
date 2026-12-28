# Cross-Bot Mail & Delegation Reference

Coordinate work across specialized Bots with persistent mailbox messages (`ello mail`) and fenced task delegations (`ello delegate`).

## 1. Persistent Mailbox (`ello mail`)

Always run `ello bot list` first to verify exact peer Bot names.

```sh
# Send actionable work or a handoff (wakes the peer by default)
ello mail send --to developer --kind handoff --item witem_01ABC \
  --body-file '/tmp/handoff.md' --idempotency-key 'mail-1'

# Record a non-blocking status update (NEVER wakes the recipient)
ello mail send --to lead --kind status --body 'Unit tests green; starting live check.'

# Ask a peer a question and wait inline for reply (default --timeout 180s)
ello mail ask --to researcher --question 'Which SQLite pragma prevents writer lock starvations?' --wait --timeout 180

# Inspect and consume pending inbox messages
ello mail inbox --limit 50
ello mail inbox --consume

# Reply to a specific message (positional <msg_id> or --to-msg)
ello mail reply msg_01ABC --body 'PR #450 is ready at HEAD abc1234.' --idempotency-key 'reply-1'
```

- **Mail guardrails**:
  - **`status` never wakes**: `--kind status` (the default) records passive state without waking the recipient's session. Use `--kind handoff`, `--kind task`, or `--kind question` whenever the recipient must act.
  - **No thank-you ping-pong**: Answer only what was asked; never send empty acknowledgement or thank-you replies that wake another Bot unnecessarily.
  - Pass `--new-session` to open a fresh target session on the peer Bot, or `--session <sid>` to target an explicit session.
  - Standalone host callers pass `--from-bot <bot>` (and optional `--from-session <sid>`).

## 2. Fenced Task Delegations (`ello delegate`)

Use `ello delegate` for structured worker tasks with dispatch fencing, isolated worktrees, per-delegation engine/model overrides, and synchronous or persistent waiting.

```sh
# Start a single delegation with harness/model/thinking overrides and an armed timeout wait
ello delegate start \
  --to developer \
  --title 'Implement skillgen drift check' \
  --instruction-file '/tmp/spec.md' \
  --item witem_01ABC \
  --worktree-mode new_child \
  --harness claude --model sonnet --thinking medium \
  --wait-timeout 1800 --wait-note 'Verify skillgen PR progress' \
  --idempotency-key 'del-1'
```

- **Batch fan-out from stdin**:
  - `--stdin-jsonl`: one JSON task spec per line for heterogeneous fan-out.
  - `--stdin-lines` + `--to <bot>` + `--title-template 'Audit {item}'`: fan out plain lines across homogeneous worker tasks.
- **Worktree modes**: `none`, `new_child`, `existing_shared_readonly`, `existing_exclusive` (pair with `--worktree <wid>` when targeting an existing worktree).

### Follow-Up, Inspect, Wait, Complete & Cancel

All single-delegation subcommands take positional `<delegation_id>`:

```sh
# Inspect one delegation or list active delegations (default --limit 100)
ello delegate status del_01ABC
ello delegate status --status running --fields id,title,status,assignee_bot_name

# Send follow-up instructions to the same worker session (or pass --fresh for a blank session)
ello delegate followup del_01ABC \
  --instruction-file '/tmp/review-fixes.md' \
  --harness codex --model gpt-5 --thinking high

# Reassign into a fresh session with a different Bot
ello delegate followup del_01ABC --to reviewer --fresh --instruction 'Perform blind audit'

# Wait synchronously while releasing concurrency slots (default --until terminal, --timeout 300s)
ello delegate wait del_01ABC --until terminal --timeout 600

# Report worker completion (dispatch fencing auto-defaults to ELLO_DISPATCH_ID)
ello delegate done del_01ABC \
  --status completed \
  --summary 'All checks and live tests green' \
  --artifact 'pr:https://github.com/org/repo/pull/450:Stacked PR' \
  --result-json '{"head_sha":"abc1234"}'

# Cancel an obsolete delegation
ello delegate cancel del_01ABC --reason 'Superseded by new plan'
```

- **Fencing guardrail**: If `ello delegate done` fails with exit `5` (`common.conflict`), a newer dispatch has already replaced yours — stop immediately and do not retry.
- **Anti-polling rule**: Never loop `ello delegate status` with `sleep`. Use `ello delegate wait <delegation_id>` for hot-path waiting, or pass `--wait-timeout` / `ello wait create --kind delegate_settled` for long-running background tasks.

## 3. Cross-Peer Mail & Delegation (`--on <peer>`)

Target a Bot on a paired Ello server using `--on <peer>` (peer alias, ID, or `server_id`) while keeping local tracking, `event_waits`, and automatic wakeup delivery intact:

```sh
# Discover local + paired-server Bots with live/cached/unverifiable freshness
ello bot list --all-peers
ello peer list

# Send cross-peer mail or ask a remote Bot (fast-fails exit 6 when offline unless --queue-if-offline)
ello mail send --on studio-win --to developer --kind handoff --body 'Run Windows suite.'
ello mail ask --on studio-win --to researcher --question 'Is GPU driver ready?' --wait --queue-if-offline

# Delegate across paired servers (1-hop limit; A -> B -> C forwarding is blocked)
ello delegate start --on studio-win --to developer --title 'Build Windows installer' --queue-if-offline
ello delegate followup del_01ABC --on studio-win --instruction 'Re-run unit tests'
ello delegate status --on studio-win
ello delegate cancel del_01ABC --queue-if-offline
```

- **Agent Run rule (`--on` vs `--target`)**: Never use global `--target <peer>` inside an Agent Run (blocked with `auth.host_token_required`); always use `--on <peer>` on `mail`/`delegate`.
- **Host pairing & trust** (host-only): `ello peer invite`, `ello peer join <uri> [--name <alias>] [--trust]`, `ello peer allow <peer> [--bot <bot>] --policy always_allow|ask|deny`, `ello peer revoke <peer>`, and `ello approvals resolve <id> --decision allow|always_allow|deny` for `peer_ask` cards.
