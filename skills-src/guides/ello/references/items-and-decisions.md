# Work Items, Artifacts & Decisions Reference

Track flat cross-Bot deliverables, share work items and artifacts, ask the owner for decisions, and inspect pending approvals.

## 1. Flat Work Items Lifecycle

Keep one work item per concrete deliverable or decision. Write titles and comments in plain human-readable words (never raw hashes or internal IDs in titles).

```sh
# List items (defaults: --limit 50; filters: --status, --bot, --project, --parent, --session, --root-only, --q)
ello items list --status in_progress --fields id,title,status,priority,revision

# Inspect one item (returns current revision, comments, shares, and links)
ello items show witem_01ABC

# Create a work item (defaults: --priority p2, --status planned)
ello items create \
  --title 'Add skills capability gate' \
  --done-means 'Offline & online tests green with zero drift' \
  --priority p1 --status in_progress \
  --idempotency-key 'item-create-1'

# Update status or fields (auto-fetches revision when --expected-revision is omitted)
ello items update witem_01ABC --status waiting --waiting-note 'Waiting on CI checks' --expected-revision 2

# Record progress checkpoints (0-100) and comments (prefer --body-file for multiline Markdown)
ello items progress witem_01ABC --percent 60 --note 'Unit tests passing; starting live checks'
ello items comment witem_01ABC --body-file '/tmp/report.md' --idempotency-key 'cmt-1'

# Mark complete (honors server closing gates)
ello items done witem_01ABC
```

- **Guardrails**:
  - Never set `--status needs_you` directly via `items create` or `items update` — always emit a real question via `ello ask` so the owner receives an interactive decision card.
  - Optimistic lock conflicts return exit `5` (`REVISION_CONFLICT`); re-read with `ello items show <id>` before retrying.
  - `ello items delete <item_id>` requires `--yes` (exit `5` if omitted).
<!-- capability: host-admin -->
  - Host operators may override closing/deletion gates with `--force --reason '<audit reason>'` on `items done` and `--force --yes` on `items delete`.
<!-- /capability -->

## 2. Sharing, Attachments & Item Artifacts

Share work items across Bots so collaborators can read or update progress without exposing unrelated private items:

```sh
ello items share witem_01ABC --with reviewer --access read --idempotency-key 'share-1'
ello items unshare witem_01ABC --with reviewer
```

- Default `--access` is `read` (`read|write`). Pass plain Bot name or ID.

Download attached files safely (blocks traversal, symlinks, and NTFS junctions):

```sh
ello items attachment get witem_01ABC att_01XYZ --out '/tmp/spec.pdf'
```

Manage structured deliverables in the item's shared artifact store (`items/<item_id>/artifacts/`):

```sh
ello items artifacts list witem_01ABC
ello items artifacts register witem_01ABC --path 'reports/qa-summary.md' --file '/tmp/qa-summary.md' --content-type 'text/markdown'
ello items artifacts info witem_01ABC --path 'reports/qa-summary.md'
```

<!-- capability: bot-session -->
## 3. Ask the Owner to Decide (`ello ask`)

Inside an Agent Run, use `ello ask` whenever owner input or a product choice is needed:

```sh
ello ask \
  --item witem_01ABC \
  --question 'Should skills install back up modified files automatically?' \
  --option 'Require --force | Skip modified files by default and back up on --force' \
  --option 'Always overwrite | Replace managed stubs immediately' \
  --recommended 'Require --force' \
  --note 'Prevents clobbering local edits'
```

- If `--item` is omitted, Ello atomically creates a bound `needs_you` work item.
- Format choices as `'Label | Short description'`; `--recommended` accepts an option label or 1-based index; `--multi` requires at least 2 `--option` values.
- Pass `--wait` (with optional `--timeout`, default `300s`, range `1–3600`, and `--cancel-on-timeout`) to wait inline for resolution while releasing execution slots.
<!-- /capability -->

## 4. Inspect & Cancel Approvals (`ello approvals`)

`ello approvals` unifies all pending/historical approval cards (`choice_ask`, `bot_offer`, `soul_edit`, `tool_approval`):

```sh
# Defaults: --state pending, --limit 50
ello approvals list --state pending
ello approvals list --kind choice_ask --state all --fields id,kind,state,title
ello approvals show inb_01ABC
ello approvals cancel inb_01ABC --reason 'Superseded by updated requirement'
```

- Inside an Agent Run, `approvals list` covers your scoped `choice_ask` and `bot_offer` cards (querying `soul_edit` or `tool_approval` emits explicit `guidance` explaining host scope boundaries).
- On a host shell, pass `--session <sid>` when cancelling a `bot_offer` card.
