# Space Workbench and Managed Browser Automation

Use this reference to run, read, wait on, and terminate leased PTY terminals, open workspace files, stage dev servers with managed/embedded browser previews (`ello space`), and drive managed browser profiles and tabs (`ello browser`).

---

## 1. Space Workbench (`ello space`)

All `ello space` subcommands require **Internal Agent Bridge** credentials. Every spawned process group is bound to one of four lease tiers (`run`, `session`, `acceptance`, or `manual`) so background servers are automatically reclaimed upon natural process exit, session archive, lease expiry, or explicit cleanup without orphan processes or stale leases.

### `ello space terminal run`

Launch a command inside a managed PTY (which the desktop `TerminalTab` attaches to directly by `terminal_id` with history replay) with optional readiness probes (process exit, TCP port, HTTP probe, or output regex).

```bash
# Start a long-lived dev server and wait for port readiness
ello space terminal run \
  --command 'pnpm --dir client dev' \
  --name 'web-dev' \
  --reuse \
  --wait-port 5173 \
  --timeout 60 \
  --lease session \
  --split right \
  --json

# Run a bounded command and wait for exit with tail output
ello space terminal run \
  --command 'go test ./...' \
  --wait-exit \
  --timeout 120 \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--command` (alias `--cmd`) | `""` | **Required.** Shell command to run in the managed PTY |
| `--name` | `""` | Terminal tab label (matched when `--reuse` is set) |
| `--reuse` | `false` | Reuse an existing running terminal with the same `--name` |
| `--wait-exit` | `false` | Wait for the command process to exit and return `exited`, `exit_code`, `command_ok` (`exit_code == 0`, distinct from top-level RPC `ok: true`), `tail_output`, and `ack_status` (`headless_ready` when headless / no UI subscriber, or `layout_applied` when UI applied layout) |
| `--wait-port` | `0` | Wait for local TCP port readiness (`1`–`65535`) |
| `--wait-http` | `""` | Wait for HTTP 2xx/3xx probe (full URL or `/path`) |
| `--wait-pattern` | `""` | Wait for PTY output matching regex |
| `--timeout` | `30` | Readiness or exit wait timeout in seconds (`0.5`–`300`) |
| `--lease` | `run` | Lease level: `run`, `session`, `acceptance`, `manual` |
| `--lease-id` | `""` | Attach terminal to an existing lease ID |
| `--item-id` | `""` | Bind lease to a Work Item ID |
| `--focus` | `false` | Focus the terminal tab on launch |
| `--split` | `right` | Target pane split: `right`, `current` |
| `--cwd` | `""` | Optional relative working directory |

### `ello space terminal read`

Read recent output lines and live process status (`alive`, `exit_code`, `output`, `truncated`) from an active or recently exited managed terminal.

```bash
ello space terminal read --terminal-id '<tid>' [--lines 80] [--json]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--terminal-id` | `""` | **Required.** Managed terminal ID (`term_...`) |
| `--lines` | `80` | Maximum tail lines to return |

### `ello space terminal wait`

Wait until a running managed terminal satisfies an output regex, local TCP port, HTTP 2xx/3xx probe, or process exit condition, returning `matched`, `alive`, `exited`, `exit_code`, `command_ok` (`exit_code == 0` when exited), and tail `output`.

```bash
ello space terminal wait \
  --terminal-id '<tid>' \
  [--wait-pattern '<regex>'] \
  [--wait-port <port>] \
  [--wait-http '<url>'] \
  [--wait-exit] \
  [--timeout 30] \
  [--lines 80] \
  [--json]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--terminal-id` | `""` | **Required.** Managed terminal ID (`term_...`) |
| `--wait-pattern` | `""` | Wait for PTY output matching regex |
| `--wait-port` | `0` | Wait for local TCP port listening (`1`–`65535`) |
| `--wait-http` | `""` | Wait for HTTP 2xx/3xx probe (full URL or `/path`) |
| `--wait-exit` | `false` | Wait until the terminal process exits |
| `--timeout` | `30` | Wait timeout in seconds (`0.5`–`300`) |
| `--lines` | `80` | Maximum tail output lines returned upon completion |

### `ello space terminal kill`

Terminate a managed terminal's process group cleanly and immediately release its associated leases and listening ports (`killed`, `released_lease_ids`, `released_ports`).

```bash
ello space terminal kill --terminal-id '<tid>' [--json]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--terminal-id` | `""` | **Required.** Managed terminal ID (`term_...`) |

### `ello space file open`

Open a confined workspace or scratch file inside the Bot Space. Accepts a positional `<path>` or `--path`.

```bash
ello space file open 'skills/ello/SKILL.md' --line 1 --mode preview --split right --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[target]` / `--path` | `""` | **Required** (either positional or `--path`). Workspace or scratch file path |
| `--line` | `0` | Highlight line number (`>= 1` when specified) |
| `--mode` | `""` | View mode: `preview`, `source`, `diff` |
| `--split` | `right` | Pane split: `right`, `current` |
| `--focus` | `true` | Focus the opened file tab |
| `--title` | `""` | Optional tab title |

### `ello space browser open`

Open an `http(s)` URL or a confined workspace / `~/.ello/worktrees/` local `.html` file inside the Bot Space embedded browser pane, returning a managed `browser_tab_id` (and `reused` flag when matching an existing origin tab). Accepts a positional `<target>` or `--url`.

```bash
ello space browser open 'http://127.0.0.1:5173' --reuse-origin=true --focus=true --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[target]` / `--url` | `""` | **Required** (either positional or `--url`). Target URL or confined local `.html` path |
| `--split` | `right` | Pane split: `right`, `current` |
| `--reuse-origin` | `true` | Reuse an existing tab on the same origin |
| `--focus` | `true` | Focus the opened browser tab |
| `--title` | `""` | Optional tab title |
| `--lease-id` | `""` | Optional associated lease ID |
| `--summary` | `""` | Optional readiness summary shown in cross-Space `StageReadyBanner` |

### `ello space stage`

Atomically start a service in a leased PTY, wait for readiness, and register/open the target URL in a managed Space browser tab (returning `browser_tab_id` and `reused`, and broadcasting over Global SSE so background staging surfaces `StageReadyBanner` even when the owner is viewing another Bot Space). Defaults `--lease` to `acceptance` so the preview server stays alive after the current run finishes. Pass `--no-open` to register the staged service and managed tab handle without forcing a foreground UI pane switch.

```bash
ello space stage \
  --command 'go run ./cmd/ello-server serve --config conf/dev.yaml' \
  --name 'ello-dev' \
  --wait-http 'http://127.0.0.1:18421/healthz' \
  --url 'http://127.0.0.1:5173' \
  --timeout 45 \
  --lease acceptance \
  --json

# Stage in background without popping open a UI tab:
ello space stage --command 'python3 -m http.server 8080' --wait-port 8080 --url 'http://127.0.0.1:8080' --no-open --json
```

Supports all `space terminal run` flags (`--command`/`--cmd`, `--name`, `--reuse`, `--wait-port`, `--wait-http`, `--wait-pattern`, `--timeout`, `--lease` [defaults to `acceptance` on `stage`], `--item-id`, `--split`, `--focus`, `--cwd`) plus `--url` (pass explicitly or derive from `--wait-port` / `--wait-http`), `--no-open` (register without forcing foreground UI open), `--reuse-origin` (default `true`), `--title`, and `--summary` (`--focus` defaults to `true` on `stage`).

### `ello space list`

List active process leases, managed terminals, and browser tabs in the current Bot Space (automatically reconciling and releasing exited terminal leases). By default, already-exited terminals are hidden and counted in `exited_hidden_count`; pass `--all` to include exited terminals.

```bash
ello space list [--all] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--all` | `false` | Include exited terminals in the listing (`include_exited=true`) |

### `ello space cleanup`

Terminate leased process groups, prune exited terminal records (returned as `report.pruned_exited_terminals`), close temporary Space tabs, and verify cleanup. Always clean up verification leases before ending a task.

```bash
# Clean up a specific lease (--lease is a backwards-compatible alias for --lease-id)
ello space cleanup --lease-id '<lease_id>' --json

# Or clean up all active leases owned by the caller
ello space cleanup --all-owned --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--lease-id` | `""` | Specific lease ID to terminate and release |
| `--lease` | `""` | Backwards-compatible alias for `--lease-id` (do not pass conflicting values) |
| `--all-owned` | `false` | Clean up all active leases owned by the caller |

---

## 2. Managed Browser Automation (`ello browser`)

`ello browser profiles` is **Dual-Mode** (uses Internal Agent Bridge inside an active Bot run, otherwise falls back to the Public Control-Plane); all other `ello browser` subcommands require the **Internal Agent Bridge**. When the Electron desktop app is online on the local `HostBridge`, `ello browser` drives the visible `BrowserTab` (`WebContentsView`) co-screen; when offline, it automatically falls back to the server's headless CDP browser pool.

**Action failure & exit-code hygiene**: Whenever `ello browser action` or `ello browser batch` encounters a failed action, blocked handoff, or failing step, the CLI exits with **non-zero status (`1`)** and prints top-level `"ok": false`, `error_code`, and `message`.

### `ello browser profiles` (Dual-Mode: Bridge or Public Control-Plane)

List available managed browser profiles (including the server-initialized `default` profile) and their scope (`global`, `bot`, `project`). Inside an active Bot run, calls the read-only bridge action `POST /internal/v1/browser/profiles`; in standalone terminals, falls back to `GET /v1/browser/profiles`.

```bash
ello browser profiles [--scope-kind global|bot|project] [--json|--text]
```

### `ello browser open`

Open a new controlled browser tab (`btab_...`).

- **Positional URL or `--url`**: Pass either `ello browser open 'https://...'` or `--url 'https://...'` (not both). Defaults to `about:blank` when omitted (explicitly passing an empty or whitespace-only URL is rejected by the CLI).
- **Automatic profile resolution**: When `--profile-id` is omitted inside an active Agent Bridge run, `ello-server` automatically resolves the default profile in scope (such as the initialized `default` profile); in standalone mode outside a Bridge run, `ello` queries `/v1/browser/profiles` and selects the unambiguous default profile.

```bash
ello browser open 'http://127.0.0.1:5173' --title 'Local App' --json
# Or with explicit profile:
ello browser open 'http://127.0.0.1:5173' --profile-id '<profile_id>' --pinned --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `[url]` / `--url` | `about:blank` | Initial URL (positional or `--url`, mutually exclusive; explicit empty strings are rejected) |
| `--profile-id` | `""` | Browser profile ID (auto-resolved when omitted) |
| `--title` | `""` | Optional tab title |
| `--pinned` | `false` | Pin the opened tab |
| `--computer-target` | `""` | Optional target host policy |

### `ello browser tabs`

List controlled browser tabs bound to the current session or project.

```bash
ello browser tabs [--session-id '<session_id>'] [--project-id '<project_id>'] --json
```

### `ello browser snapshot`

Capture a DOM/accessibility snapshot with stable element references (`@e1`, `@e2`, ...). When `--tab-id` is omitted, defaults to the current session's most recently active open tab.

```bash
ello browser snapshot [--tab-id 'btab_01...'] --delta=true --interactive-only=true --compact=true --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | Browser tab ID (`btab_...`); defaults to the current session's most recently active open tab when omitted |
| `--delta` | `true` | Emit incremental delta snapshot |
| `--interactive-only` | `true` | Include interactive element references only |
| `--compact` | `true` | Collapse empty container nodes |
| `--selector` | `""` | Optional CSS selector scope |

### `ello browser screenshot`

Shortcut to capture a screenshot of a managed browser tab. Defaults `--tab-id` to the current session's most recently active open tab when omitted, and supports `--out '<file.png>'` to save the decoded PNG atomically (`0600`) and emit compact metadata `{ok, saved_path, bytes}`.

```bash
ello browser screenshot [--tab-id 'btab_01...'] [--out './artifacts/page.png'] [--selector '<css>'] [--timeout-ms 15000] --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | Browser tab ID (`btab_...`); defaults to the current session's most recently active open tab when omitted |
| `--out` | `""` | Atomically save decoded PNG (`0600`) to file and emit `{ok, saved_path, bytes}` |
| `--selector` | `""` | Optional CSS selector to capture a specific element |
| `--timeout-ms` | `15000` | Capture timeout in milliseconds (`100`–`120000`) |

### `ello browser action`

Execute a single controlled browser action against a tab.

Supported action kinds: `goto`, `click`, `fill`, `type`, `select`, `press`, `scroll`, `hover`, `wait`, `upload`, `dialog`, `eval`, `read`, `screenshot`, `snapshot`.

- **Default recent tab**: `--tab-id` may be omitted for `--action screenshot` and `--action snapshot` (defaults to the current session's most recently active open tab); mutating actions (`click`, `fill`, `goto`, etc.) require an explicit `--tab-id`.

- **Direct PNG screenshot export (`--action screenshot --out '<file>'`)**: Pass `--out '<file>'` to atomically decode and write the PNG directly to disk (file mode `0600` with strict path and symlink/Junction checks) and return compact metadata `{ok, saved_path, bytes}` instead of flooding output with raw base64. `--out` is only permitted with `--action screenshot`.
- **Native JavaScript dialogs (`--action dialog`)**: Handle native browser `alert`, `confirm`, and `prompt` dialogs cleanly without hanging page execution (pass `--value` to accept/dismiss or supply prompt input).

```bash
# Click an element with URL drift protection
ello browser action \
  --tab-id 'btab_01...' \
  --action click \
  --ref '@e12' \
  --expect-url 'http://127.0.0.1:5173/settings' \
  --timeout-ms 15000 \
  --json

# Save screenshot directly to a 0600 PNG file
ello browser action \
  --tab-id 'btab_01...' \
  --action screenshot \
  --out './artifacts/page.png' \
  --json

# Handle a native alert/confirm/prompt dialog
ello browser action \
  --tab-id 'btab_01...' \
  --action dialog \
  --value 'accept' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | Browser tab ID (`btab_...`); required for mutating actions, optional for `screenshot`/`snapshot` (defaults to latest active session tab) |
| `--action` | `""` | **Required.** Browser action kind (see list above) |
| `--url` | `""` | Navigation URL for `goto` |
| `--ref` | `""` | Snapshot element ref (e.g. `@e1`) |
| `--selector` | `""` | CSS selector |
| `--value` | `""` | Text value for `fill` / `type` / `select` / `eval` / `dialog` |
| `--secret-ref` | `""` | Managed credential handle for `fill` / `type` (prefer over plaintext `--value`) |
| `--key` | `""` | Key name for `press` (e.g. `Enter`) |
| `--expect-url` | `""` | Guard ensuring current page URL matches before acting |
| `--out` | `""` | Only valid with `--action screenshot`: atomically save decoded PNG (`0600`) to file and emit `{ok, saved_path, bytes}` |
| `--timeout-ms` | `15000` | Action timeout in milliseconds (`100`–`120000`) |

### `ello browser batch`

Execute an ordered JSON array of action steps in one round trip. Exits with code `1` and top-level `"ok": false` if any step fails.

```bash
ello browser batch \
  --tab-id 'btab_01...' \
  --steps-json '[{"action":"fill","ref":"@e3","value":"hello"},{"action":"click","ref":"@e4"}]' \
  --bail=true \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | **Required.** Browser tab ID (`btab_...`) |
| `--steps-json` | `""` | **Required.** Non-empty JSON array of action objects |
| `--bail` | `true` | Abort remaining steps on first failure |
| `--expect-url` | `""` | Expected current URL guard |

### `ello browser close`

Close a managed browser tab (`--force` requests forced close subject to server ownership policy).

```bash
ello browser close --tab-id 'btab_01...' [--force] --json
```

### `ello browser handoff-resume`

Resume automation on a browser tab after human intervention (login, MFA/passkey, CAPTCHA, payment approval, or download confirmation) finishes or is cancelled. **Never attempt to bypass CAPTCHAs or authentication gates automatically.**

```bash
ello browser handoff-resume \
  --tab-id 'btab_01...' \
  --action completed \
  --note 'Owner completed SSO sign-in' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | **Required.** Browser tab ID (`btab_...`) |
| `--action` | `completed` | `completed` or `cancel` |
| `--note` | `""` | Optional handoff note |
