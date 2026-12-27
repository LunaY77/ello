---
name: verify-ello
description: "Drive and verify the real Ello desktop application (isolated Go ello-server daemon plus built Electron 40 shell and live AI engines) end to end. Use when verifying full-stack Ello changes, UI flows, engine runtime behavior, bundled ello CLI skill workflows, three-tier permission modes (ask / accept_edits / full_access), multimodal chat, web annotations, multi-bot mail, work items, or session handover."
---

# Verify Ello

Verify Ello against an isolated `ello-server` daemon + built Electron 40 window. Never substitute mock tests or `fake-backend` for an interactive desktop run. Consult [features/README.md](./features/README.md) for stable selectors and runtime gotchas.

- **Daemon & CLI boundary**: Always run the compiled `ello-server` control-plane binary under an isolated `ELLO_HOME`; the standalone `ello` CLI is a pure HTTP/SSE client and does not host a server.
- **Permission model**: Capabilities are governed exclusively by the three-tier permission modes (`ask`, `accept_edits`, `full_access`) and token scopes (`local_admin`, `ui_client`, `agent_run`). There are no per-tool boolean switches.

## Model Priority Policy

| Engine | Primary live verification model | Quota fallback |
| :--- | :--- | :--- |
| **Claude Code (`claude`)** | `Kimi K3.2 Flash` | `GLM-5.4` |
| **Antigravity (`agy`)** | `claude-sonnet-5-5` (`low`) | `gemini-4-helium` (`low`) |
| **Ello Native (`native`)** | Primary model in `models.json` | Provider fallback in `models.json` |

## Workflow

```bash
mkdir -p "$HOME/.cache/ello-verify"
export STATE_DIR="$(mktemp -d "$HOME/.cache/ello-verify/state.XXXXXX")"
export EVIDENCE_DIR="$(mktemp -d "$HOME/.cache/ello-verify/evidence.XXXXXX")"

# 1. Launch isolated ello-server + Electron 40 (--skip-build only when dist/ matches HEAD)
./.agents/skills/verify-ello/scripts/control-ello.mjs launch \
  --state-dir "$STATE_DIR" --evidence-dir "$EVIDENCE_DIR"

# 2. Pre-flight health, migrations, zero console/page errors, engine auth probe, ~/.ello baseline
./.agents/skills/verify-ello/scripts/control-ello.mjs doctor --state-dir "$STATE_DIR"

# 3. Run deterministic core regression or a custom Playwright journey script
./.agents/skills/verify-ello/scripts/control-ello.mjs run-script \
  --state-dir "$STATE_DIR" \
  --script ./.agents/skills/verify-ello/scripts/smoke-regression.mjs

# 4. Capture ad-hoc window / WebContentsView screenshots & DB + SessionJournal dumps
./.agents/skills/verify-ello/scripts/control-ello.mjs screenshot --state-dir "$STATE_DIR" --name "settled"
./.agents/skills/verify-ello/scripts/control-ello.mjs inspect --state-dir "$STATE_DIR" --session "<sid>" --out "inspect.json"

# 5. Mandatory cleanup (also after failures; NEVER run pkill/killall)
./.agents/skills/verify-ello/scripts/control-ello.mjs cleanup --state-dir "$STATE_DIR"
```

## AI Echo Proof Standard

Every feature passing context, instructions, attachments, skills, permissions, mail, items, or handover into an engine requires **all three** artifacts in `$EVIDENCE_DIR`:

1. **AI Echo / real CLI output**: seed a run-unique nonce token (in PNG, HTML annotation, `SOUL.md`, `MEMORY.md`, or mail body) and assert the assistant reply in `div[role="log"]` echoes it verbatim.
2. **Screenshots**: PNGs (`animations: "disabled"`) under `$EVIDENCE_DIR/screenshots/` (+ `ctx.saveBrowserTabScreenshot(browserTabId, slug)` whenever `BrowserTab` is involved).
3. **Persistence dump**: `control-ello.mjs inspect` exporting SQLite rows (`bots`, `sessions`, `runs`, `session_nodes`, `bot_messages`, `work_items`) and the session journal JSONL under `$ELLO_HOME/sessions/`.

## Scripts & Reference Maps

- [scripts/control-ello.mjs](./scripts/control-ello.mjs): `launch`, `doctor`, `run-script`, `screenshot`, `inspect`, `cleanup`.
- [scripts/smoke-regression.mjs](./scripts/smoke-regression.mjs): deterministic desktop smoke regression (brand SVGs, live Claude multi-turn, per-turn `ChangedFilesCard` + `DiffView`, 0px alignment, `TurnRail` summary/bottom highlight, sibling isolation).
- [scripts/electron-daemon.mjs](./scripts/electron-daemon.mjs): `_electron.launch` host + zero-gap `telemetry.jsonl` collector.
- [features/README.md](./features/README.md): selector quick-reference & gotchas index.
