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
- On-demand read-only DevTools MCP config: `ello browser devtools-config --tab-id "btab_..." --json`

## Rules

- Prefer `--secret-ref "<sec_id>"` instead of plaintext `--value` when filling credentials.
- **Human handoff hard rule**: If any response returns `paused_for_handoff: true` or `error_code: "BROWSER_HANDOFF_REQUIRED"`, **STOP immediately** and tell the user to complete the login / 2FA / CAPTCHA / payment in the right-split browser tab and click **"我已完成，交回给 Bot ▶"** (or resolve the Inbox item). **NEVER** call `handoff-resume` yourself — human handoff completion is strictly human-only and self-resume is hard-blocked (`403 BROWSER_HANDOFF_HUMAN_ONLY`).
- If a response returns `error_code: "USER_TYPING_BUSY"`, back off briefly without stealing focus while the user finishes typing or IME composition.
