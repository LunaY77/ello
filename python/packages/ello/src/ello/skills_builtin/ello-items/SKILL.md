---
name: ello-items
description: Manage first-class Work Items (status transitions, optimistic-lock revisions, done criteria) and Git worktree leases/handovers via `ello items` and `ello worktree`.
---

# Ello Work Items & Worktree CLI

All commands emit JSON (`--json` by default). On `ok: false`, inspect `error_code` and `usage_hint`.

## Work Items (`ello items`)

- List items in your Bot or Swarm scope:
  `ello items list [--status planned|in_progress|needs_you|waiting|done|cancelled] [--parent <item_id>] [--root-only] [--q "<keyword>"] --json`
- Inspect a single item (including current `revision`, comments, and links):
  `ello items show <item_id> --json`
- Create a deliverable item (pass `--owner "<Bot Name>"` when delegating a child item to another Bot):
  `ello items create --title "<title>" [--owner "<bot_id_or_name>"] [--description "<details>"] [--done-means "<acceptance criteria>"] [--status planned|in_progress] [--priority p0|p1|p2|p3] [--parent <item_id>] [--worktree <worktree_id>] --json`
- Update status, owner, or fields with optimistic locking (`revision` from `create`/`show`):
  `ello items update <item_id> --expected-revision <n> [--status in_progress|needs_you|waiting] [--owner "<bot_id_or_name>"] [--waiting-note "<what it waits on>"] [--title "<new title>"] --json`
- Close a completed item (automatically fetches `revision` if `--expected-revision` is omitted and enforces close gates):
  `ello items done <item_id> [--expected-revision <n>] --json`

## Worktrees (`ello worktree`)

- List project worktrees and lease holders:
  `ello worktree list [--project <project_id>] [--hide-bot-workspaces] --json`
- Create an isolated branch worktree with an exclusive lease:
  `ello worktree create --branch "<branch>" [--base-branch "<ref>"] [--project <project_id>] --json`
- Hand over a worktree to another Bot:
  `ello worktree handover <worktree_id> --to "<bot_id>" [--instruction "<context>"] --json`
- Release a worktree lease (and optionally delete non-primary worktree):
  `ello worktree release <worktree_id> [--delete] [--delete-branch] --json`
