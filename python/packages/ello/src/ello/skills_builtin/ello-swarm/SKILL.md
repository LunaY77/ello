---
name: ello-swarm
description: Coordinate multi-bot Swarm tasks (with atomic dispatch_id fencing and Unix pipe fan-out) and peer Bot Mailbox messaging via `ello swarm` and `ello mail`.
---

# Ello Swarm & Bot Mailbox CLI

All commands return JSON (`--json` default). On `ok: false`, inspect `error_code` and `usage_hint` to correct arguments immediately.

## Swarm Commands

- Spawn one task (pass `--work-item "<item_id>"` to bind the task and hand ownership of a child item to the assignee):
  `ello swarm spawn --to "<Bot Name>" --title "<task>" [--work-item "<item_id>"] [--spec-json '{"scope":"..."}'] [--swarm-id "<id>"] --json`
- Unix pipe fan-out (JSONL or plain lines; **note**: commands containing a shell pipe `|` escalate to L2 human approval outside `full_access` mode — for approval-free fan-out, prefer single-command `ello swarm spawn` calls without `|` or confirm the session is in `full_access`):
  `git diff --name-only | ello swarm spawn --stdin-lines --to "Code Reviewer" --title-template "Review {item}" --json`
  `printf '{"to":"Bot A","title":"Part 1"}\n{"to":"Bot B","title":"Part 2"}\n' | ello swarm spawn --stdin-jsonl --json`
- Check swarm progress:
  `ello swarm status [--swarm-id "<id>"] [--status running|completed|failed] --json`
- Reassign a task (invalidates prior dispatch):
  `ello swarm reassign --task "<task_id>" --to "<Bot Name>" [--reason "<why>"] --json`
- Complete or report task status (fenced):
  `ello swarm complete --task "<task_id>" --dispatch "<dispatch_id>" [--status completed|failed|blocked|running] [--result-json '{...}'] --json`

## Mailbox Commands

- Send async message:
  `ello mail send --to "<Bot Name>" --body "<message>" [--kind status|broadcast|handoff] --json`
- Ask a peer and suspend in-place (releases LLM concurrency slot while waiting):
  `ello mail ask --to "<Bot Name>" --question "<question>" --wait [--timeout 120] --json`
- Read unread mailbox messages:
  `ello mail inbox [--consume] --json`
- Reply to a peer message (hot-wakes waiting peer or cold-wakes via `mailbox_wake`):
  `ello mail reply --to-msg "<msg_id>" --body "<answer>" --json`

## Propose a New Specialist Bot (`ello bot create --offer`)

When the user asks to set up a dedicated specialist Bot (or work clearly calls for a new role not covered by existing peers), propose one via an interactive confirmation card in the chat stream (never silently create bots):

```bash
ello bot create --offer --name "<Name>" --role "<One-line role>" \
  [--soul "<Instructions markdown>"] [--engine native|claude|codex|agy] \
  [--model "<model_id>"] [--effort low|medium|high|xhigh] \
  [--perm inherit|ask|accept_edits|smart_auto|full_access] \
  [--project "<project_id>"] [--no-web|--no-browser|--no-terminal] --json
```

The command immediately posts a pending `BotCreateOfferCard` into the current session for the user to inspect, edit, or confirm.

## Rules

- **Fencing Iron Rule**: Always pass your exact `--dispatch <dispatch_id>` (or `ELLO_DISPATCH_ID`) to `ello swarm complete`. If you receive `409 STALE_DISPATCH`, your task was reassigned—stop work on that task immediately and do not retry overwriting.
- **Scoped Routing**: Target bot names (or `bot:<bot_id>`) always resolve inside your current `swarm_id`; never leak tasks across independent swarms.
- **Wait Without Starving**: Prefer `ello mail ask --wait` when blocked on a peer; Ello frees your LLM slot automatically until the reply arrives.
