---
name: ello-browser
description: Inspect and automate browser tabs via `ello browser` with `btab_` IDs, delta snapshots, and governed approvals.
---

# Ello Browser CLI

All browser operations go through Ello's governed browser service (permissions, L3 vault guards, secret redaction, and human handoff). Always use `--tab-id btab_...`.

## Commands

- List tabs: `ello browser tabs [--session-id "<sid>"] --json`
- Open tab: `ello browser open --profile-id "<pid>" --url "https://..." [--title "<title>"] --json`
- Snapshot (incremental `--delta` by default): `ello browser snapshot --tab-id "btab_..." [--delta/--no-delta] [--selector "<css>"] --json`
- Single action (`goto|click|fill|type|press|scroll|hover|wait|read|screenshot`):
  `ello browser action --tab-id "btab_..." --action click --ref "@e1" --json`
- Batch steps: `ello browser batch --tab-id "btab_..." --steps-json '[{"action":"click","ref":"@e1"}]' [--bail/--no-bail] --json`
- Close bot-owned tab: `ello browser close --tab-id "btab_..." --json`
- Resume after human handoff: `ello browser handoff-resume --tab-id "btab_..." --action completed --json`
- On-demand read-only DevTools MCP config: `ello browser devtools-config --tab-id "btab_..." --json`

## Rules

- Prefer `--secret-ref "<sec_id>"` instead of plaintext `--value` when filling credentials.
- If a response returns `paused_for_handoff: true`, stop writes on that tab until the user completes handoff.
- If a response returns `error_code: "USER_TYPING_BUSY"`, back off briefly without stealing focus while the user finishes typing or IME composition.
