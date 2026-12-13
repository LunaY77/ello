---
name: ello-computer
description: Operate local native desktop apps in background mode via `ello computer` (MIT cua-driver + L3/L2 safety guardrails).
---

# Ello Computer Use CLI

All desktop GUI automation goes through Ello's governed Computer Use control plane backed by MIT `trycua/cua-driver` (true background delivery without stealing user focus or physical pointer).

## Priority & Scope Rules

1. **Prefer API / CLI / `ello browser` first**: Never use `ello computer` when a shell command, HTTP API, or `ello browser` can accomplish the task.
2. **Owner-only opt-in**: Computer Use is disabled by default (`COMPUTER_USE_DISABLED`) and requires both the local owner's global opt-in and the Bot's `tools_config.computer_use` grant. Agents cannot self-enable Computer Use — if disabled, stop and ask the owner to enable it locally.
3. **Background first**: Always default to `--scope window --delivery-mode background`. Only request `--delivery-mode foreground` or `--scope desktop` when background delivery is unavailable; foreground/desktop actions require L2 user approval in Inbox.
4. **Honest verification**: Never assume an action succeeded when `verification.state == "unverified"`. Immediately re-run `ello computer snapshot` to confirm the real UI state. On `VERIFICATION_FAILED` (`contradicted`), stop and inspect before retrying.
5. **Hard stop on guardrails**: If a call returns `approval_required: true`, `HARD_BLOCKED_L3` (password managers, Keychain Access, Apple Passwords, System Settings, OS security/TCC/Touch ID prompts), or `COMPUTER_DANGEROUS_HOTKEY_BLOCKED` (`Cmd+Q`, lock screen, etc.), stop immediately and ask the user — never attempt to bypass.
6. **Secret hygiene**: Pass sensitive text via `--secret-ref "<sec_id>"` or `--text-stdin`; never place passwords or tokens in CLI arguments.

## Commands

- Check host/driver/TCC status: `ello computer status --json`
- List safe running apps & windows: `ello computer apps --json`
- Read window accessibility tree: `ello computer snapshot --app "<App>" [--window-id "<wid>"] --json`
- Execute governed background action:
  `ello computer action --app "<App>" --action click|set_value|type|press|hotkey|scroll|drag [--ref "<token>"] [--x <n> --y <n>] --json`
- Background window screenshot (`ScreenCaptureKit`): `ello computer screenshot --app "<App>" [--window-id "<wid>"] --json`
