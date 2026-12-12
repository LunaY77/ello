---
name: verify-ello
description: "Drive and verify the real Ello desktop application (isolated Python ello serve plus built Electron 40 shell and live AI engines) end to end. Use when verifying full-stack Ello changes, UI flows, engine runtime behavior, built-in ello-* skills, tool switches, multimodal chat, web annotations, multi-bot mail, work items, or session handover."
---

# Verify Ello

Verify Ello against a disposable `ello serve` instance and a built Electron 40 window. Do not substitute mock unit tests, `fake-backend`, or HTTP status checks for an interactive desktop run. Read the [feature verification map](./features/README.md) before driving a user journey.

## Launch

Create two separate directories outside the repository and outside `~/.ello`. `STATE_DIR` holds the disposable `ELLO_HOME`, Electron `userData`, sample Git repository, and PID metadata. `EVIDENCE_DIR` holds screenshots, logs, and database proof that survive teardown.

```bash
mkdir -p "$HOME/.cache/ello-verify"
export STATE_DIR="$(mktemp -d "$HOME/.cache/ello-verify/state.XXXXXX")"
export EVIDENCE_DIR="$(mktemp -d "$HOME/.cache/ello-verify/evidence.XXXXXX")"

./.agents/skills/verify-ello/scripts/control-ello.mjs launch \
	--state-dir "$STATE_DIR" \
	--evidence-dir "$EVIDENCE_DIR"
```

`launch` performs these steps and exits non-zero if any step fails:

1. Validates `--state-dir` and `--evidence-dir` before creating any directory, rejecting overlapping paths or any path overlapping `~/.ello`, `$HOME` itself, or the Git repository root. Writes `$STATE_DIR/.ello-verify-sentinel.json` (`ello-verify-state-v1`) and hashes file metadata in `~/.ello` into `$STATE_DIR/home-ello-baseline.json`.
2. Installs missing worktree dependencies (`uv sync --locked` and `pnpm --dir client install --frozen-lockfile`) and builds `@ello/desktop-electron` plus `@ello/app` (pass `--skip-build` only when `dist/` already matches `HEAD`).
3. Allocates two free loopback ports (`apiPort` other than `8765`, plus `cdpPort`) and writes `$STATE_DIR/ello-home/config.toml` (`0600`) with `allow_full_access = true` and read-only `[models]` pointing at `~/.ello/models.json` or `.env.live` (including `ELLO_LIVE_API_KEY_ENV` indirect resolution).
4. Starts `uv run --directory python ello serve` in an isolated process group with `ELLO_HOME="$STATE_DIR/ello-home"` and `ANTHROPIC_MODEL="zai/glm-5.4[1m]"`. Waits until `$ELLO_HOME/run/api.token` exists and `GET /v1/health` returns `200` with `db_ok: true` and `draining: false`.
5. Seeds a disposable Git repository at `$STATE_DIR/sample-repo` when `STATE_DIR` sits under `$HOME` or `/Volumes` (or a sentinel-tracked `$HOME/.cache/ello-verify-repo-*/sample-repo` cleaned on failure and teardown when `STATE_DIR` sits under `/tmp`), recorded as `state.sampleRepoDir`, so `POST /v1/projects` browse-root checks pass and Terminal PTY plus Code Explorer run against real Git worktrees instead of `mock-zsh`.
6. Launches [electron-daemon.mjs](./scripts/electron-daemon.mjs) via Playwright `_electron.launch` against `client/packages/app/dist/index.html` (`file://`), `--use-mock-keychain`, `--user-data-dir="$STATE_DIR/electron-user-data"`, and `--remote-debugging-port=<cdpPort>`. Captures renderer `console.error`, `pageerror`, `requestfailed`, and main-process crashes from startup (`t=0`) into `$STATE_DIR/telemetry.jsonl`.
7. Clicks **使用这台 Mac 上的 Ello** (or **Use Ello on this Mac**) on `ConnectScreen` unless `--stay-on-connect-screen` is set, waits for `[data-testid="status-connection"]` to report online, saves `$EVIDENCE_DIR/screenshots/launch-ready.png`, and writes `$STATE_DIR/state.json`.

## Doctor

Run `doctor` before every journey and whenever the window or backend behaves unexpectedly.

```bash
./.agents/skills/verify-ello/scripts/control-ello.mjs doctor \
	--state-dir "$STATE_DIR"
```

`doctor` is read-only, writes `$EVIDENCE_DIR/doctor.json`, and fails if any check below fails:

- `process_and_port_ownership` confirms `servePid`, `daemonPid`, and `electronPid` are alive, `apiPort` is held by our `ello serve` lock holder, and `electronPid` carries `--user-data-dir=$STATE_DIR/electron-user-data`.
- `health_200` confirms `GET /v1/health` returns HTTP `200` with `status == "ok"`, `db_ok == true`, `draining == false`, and `api_schema_version == 2`.
- `sqlite_migrations` queries `$ELLO_HOME/ello.db` with `sqlite3 -readonly` to confirm `alembic_version` is populated, at least `36` tables exist, and `PRAGMA foreign_key_check` returns zero rows.
- `electron_renderer_and_zero_errors` connects over CDP, confirms `window.elloDesktop.isElectron == true` on `file://.../app/dist/index.html`, confirms `proxyHasToken("local") == true`, and asserts `consoleErrors == 0`, `pageErrors == 0`, and `mainProcessErrors == 0` in `telemetry.jsonl`.
- `engines_auth_ready` calls `POST /v1/harnesses/probe` for `claude`, `agy`, and `native`, requiring all three to report `installed: true` and `healthy: true`, `claude` to expose model `zai/glm-5.4[1m]`, and `native` to expose authenticated models (failing honestly whenever `modelsSource` fell back to `smoke-noop`).
- `host_home_ello_untouched` compares `~/.ello` against `home-ello-baseline.json` and requires zero added, removed, or modified files.

## Drive

Drive the live Electron 40 window by passing a Playwright module to `control-ello.mjs run-script`. The runner connects to `state.cdpEndpoint` via `chromium.connectOverCDP`, selects the workbench `Page` (`window.elloDesktop.isElectron === true`), runs your exported `run(ctx)` function, and closes only the CDP socket on exit.

```bash
./.agents/skills/verify-ello/scripts/control-ello.mjs run-script \
	--state-dir "$STATE_DIR" \
	--script "$STATE_DIR/drive-journey.mjs"
```

Every `run(ctx)` script receives `page`, `state`, `apiFetch(path, options)`, `querySqlite(sql)`, `readSessionJournal(sessionId)`, `assertZeroErrors()`, `saveScreenshot(slug)`, `saveBrowserTabScreenshot(browserTabId, slug)`, and `writeEvidenceJson(relFile, payload)`.

Use stable handles from the current Workbench v2 UI:

- Global rail (`AppRail`): `[data-testid="rail-bots"]`, `[data-testid="rail-tasks"]` (`#/mission-control`), `[data-testid="rail-automations"]`, `[data-testid="rail-connectors"]`, `[data-testid="rail-account"]`.
- Empty home & Bot creation: `[data-testid="home-create-first-bot"]`, `[data-testid="sidebar-add-menu"]`, `[data-testid="sidebar-menu-new-bot"]`, `#nb-handle`, `button[aria-label="Agent 与模型" | "Agent and model"]`.
- Project binding: `[data-testid="composer-add-project"]`, `#ap-path` (pass `ctx.state.sampleRepoDir`), `#ap-name`, then open a `draft` sub-session via `[data-testid="space-tab-add-primary"]` -> `[data-testid="space-add-draft-primary"]` and click `[data-testid="composer-worktree-trigger"]` -> `button[data-worktree-id]` before sending the first message so `POST /v1/sessions` binds `worktree_id`.
- Composer, model, and permission pickers: `[data-testid="model-picker-trigger"]`, `[role="menuitemradio"][data-model-id="zai/glm-5.4[1m]"]`, `[data-testid="permission-trigger"]`, `[role="menuitemradio"][data-perm-mode="full_access"]`, `[data-testid="composer-editor"]`, `input[type="file"][data-testid="composer-file"]`, `button[data-action-mode="send"]`, `button[data-action-mode="stop"]`.
- Transcript & traces: `div[role="log"]`, `[data-testid="user-message"]`, `div[data-draft][aria-busy="true"]`, `[data-testid="streaming-tool-trace"]`, `[data-testid="process-trace"]`, `[data-testid="diff-view"]`, `[data-testid="run-error-card"]`.
- Right inspector (`[data-testid="workspace-inspector-panel"]`): `[data-testid="inspector-tab-home"]`, `[data-testid="inspector-tab-memory"]` (`[data-testid="bot-memory-tab-soul"]`, `[data-testid="bot-memory-tab-topics"]`), `[data-testid="inspector-tab-settings"]`.
- Central Bot Spaces (`[data-testid="space-tab-bar"]`): `[data-testid="space-tab-add-primary"]`, `[data-testid="space-split-toggle"]`, `[data-testid="browser-tab"]`, `[data-testid="browser-inspect-btn"]`, `[data-testid="composer-browser-comments-bar"]`, `[data-testid="code-browser-panel"]`, `[data-testid="terminal-surface"]`.

When driving the built-in browser in Electron, `BrowserTab` mounts a native `WebContentsView` above the React DOM. A normal `page.screenshot()` captures only the React frame; pair it with `ctx.saveBrowserTabScreenshot(browserTabId, slug)` or `control-ello.mjs screenshot --browser-tab-id <btab_id>` to capture the embedded web page.

## Evidence

Every live Claude Code verification run must select model `zai/glm-5.4[1m]` (`display_name` shown in the UI as **GLM-5.4 · Z.ai** or **glm-5.4 (zai)**).

Apply the **AI Echo Proof** standard to every feature that delivers context, instructions, tools, or attachments to an engine (`SOUL.md`, `MEMORY.md`, `ello-*` skills, tool switches, image uploads, web annotations, `ello mail`, work items, and session handover). HTTP `200` responses and rendered toggles never count as proof on their own. Capture all three artifacts in `$EVIDENCE_DIR` before marking a journey passed:

1. **AI Echo or real CLI output.** Seed a run-unique nonce token (for example `ECHO-9F42` rendered inside a PNG, inside an HTML element annotation, inside `SOUL.md`, or inside an `ello mail` body). Require the assistant reply in `div[role="log"]` to repeat that exact token or report the real CLI output produced during the run.
2. **Window screenshots.** Save deterministic PNG screenshots (`animations: "disabled"`) showing both the user trigger and the settled UI state under `$EVIDENCE_DIR/screenshots/`. Include the `WebContentsView` screenshot whenever `BrowserTab` is part of the journey.
3. **On-disk persistence (`SessionJournal` and SQLite).** Run `control-ello.mjs inspect` to dump SQLite rows (`bots`, `sessions`, `runs`, `session_nodes`, `bot_messages`, `work_items`) and `$ELLO_HOME/sessions/<sid>.v4.jsonl` into `$EVIDENCE_DIR/`. Note that `native` writes `function_call` and `function_call_output` items directly to `.v4.jsonl`, while subprocess engines (`claude`, `agy`, `codex`) persist `run.started`, `assistant` message items, and `run.ended` in `.v4.jsonl` and record tool counts in SQLite `runs.usage_json` (`$.tool_calls`) plus domain tables (`bot_messages`, `work_items`).

```bash
./.agents/skills/verify-ello/scripts/control-ello.mjs screenshot \
	--state-dir "$STATE_DIR" \
	--name "journey-settled"

./.agents/skills/verify-ello/scripts/control-ello.mjs inspect \
	--state-dir "$STATE_DIR" \
	--session "<sess_id>" \
	--out "journey-db-and-journal.json"
```

## Cleanup

Always run `cleanup` when finished and after any failed iteration. Never run `pkill -f electron`, `pkill -f ello`, or `killall`, because those commands kill the operator's active desktop windows and unrelated worktrees.

```bash
./.agents/skills/verify-ello/scripts/control-ello.mjs cleanup \
	--state-dir "$STATE_DIR"
```

`cleanup` refuses to delete any `--state-dir` that lacks both a verified `state.json` and `.ello-verify-sentinel.json`, redacts tokens (`api.token`, `stk_*`, `rtok_*`, `?ticket=*`, `Bearer`, `sk-*`) line by line when archiving `telemetry.jsonl` and daemon logs into `$EVIDENCE_DIR/logs/`, terminates only the recorded `electronPid`, `-daemonPgid`, `serveLockPid`, and `-servePgid` after verifying isolated-path ownership via `ps` and `lsof`, confirms full process-group exit and zero listeners on `apiPort` and `cdpPort`, re-checks `~/.ello` against `home-ello-baseline.json`, deletes `$STATE_DIR`, verifies `$EVIDENCE_DIR` still holds all proof artifacts, and writes `$EVIDENCE_DIR/cleanup.json`.

## Helpers

- [scripts/control-ello.mjs](./scripts/control-ello.mjs) provides `launch`, `doctor`, `run-script`, `screenshot`, `inspect`, and `cleanup`.
- [scripts/electron-daemon.mjs](./scripts/electron-daemon.mjs) owns the Playwright `_electron.launch` handle and streams zero-gap startup and runtime error telemetry to `telemetry.jsonl`.
- [features/README.md](./features/README.md) indexes all mapped desktop verification journeys and baseline preconditions.

As Ello evolves, run `/maintain-verification-skill` to audit and update [features/](./features/README.md) against new routes, selectors, and CLI commands.
