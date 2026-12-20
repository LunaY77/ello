# Space Workbench and Managed Browser Automation

Use this reference to run leased PTY terminals, open workspace files, stage dev servers with embedded browser previews (`ello space`), and drive managed browser profiles and tabs (`ello browser`).

---

## 1. Space Workbench (`ello space`)

All `ello space` subcommands require **Internal Agent Bridge** credentials. Every spawned process group is bound to one of four lease tiers (`run`, `session`, `acceptance`, or `manual`) so background servers are automatically reclaimed upon lease expiry and temporary Space tabs close cleanly without orphan processes.

### `ello space terminal run`

Launch a command inside a managed PTY (which the desktop `TerminalTab` attaches to directly by `terminal_id` with history replay) with optional readiness probes (TCP port, HTTP probe, or output regex).

```bash
ello space terminal run \
  --cmd 'pnpm --dir client dev' \
  --name 'web-dev' \
  --reuse \
  --wait-port 5173 \
  --timeout 60 \
  --lease session \
  --split right \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--cmd` | `""` | **Required.** Shell command to run in the managed PTY |
| `--name` | `""` | Terminal tab label (matched when `--reuse` is set) |
| `--reuse` | `false` | Reuse an existing running terminal with the same `--name` |
| `--wait-port` | `0` | Wait for local TCP port readiness (`1`–`65535`) |
| `--wait-http` | `""` | Wait for HTTP 2xx/3xx probe (full URL or `/path`) |
| `--wait-pattern` | `""` | Wait for PTY output matching regex |
| `--timeout` | `30` | Readiness probe timeout in seconds (`0.5`–`300`) |
| `--lease` | `run` | Lease level: `run`, `session`, `acceptance`, `manual` |
| `--lease-id` | `""` | Attach terminal to an existing lease ID |
| `--item-id` | `""` | Bind lease to a Work Item ID |
| `--focus` | `false` | Focus the terminal tab on launch |
| `--split` | `right` | Target pane split: `right`, `current` |
| `--cwd` | `""` | Optional relative working directory |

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

Open an `http(s)` URL or a confined workspace / `~/.ello/worktrees/` local `.html` file inside the Bot Space embedded browser pane. Accepts a positional `<target>` or `--url`.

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

Atomically start a service in a leased PTY, wait for readiness, and open the target URL in the Space embedded browser (broadcasting over Global SSE so background staging surfaces `StageReadyBanner` even when the owner is viewing another Bot Space). Defaults `--lease` to `acceptance` so the preview server stays alive after the current run finishes.

```bash
ello space stage \
  --cmd 'go run ./cmd/ello-server serve --config conf/dev.yaml' \
  --name 'ello-dev' \
  --wait-http 'http://127.0.0.1:18421/healthz' \
  --url 'http://127.0.0.1:5173' \
  --timeout 45 \
  --lease acceptance \
  --json
```

Supports all `space terminal run` flags (`--cmd`, `--name`, `--reuse`, `--wait-port`, `--wait-http`, `--wait-pattern`, `--timeout`, `--lease` [defaults to `acceptance` on `stage`], `--item-id`, `--split`, `--focus`, `--cwd`) plus `--url` (pass explicitly or derive from `--wait-port` / `--wait-http`), `--reuse-origin` (default `true`), `--title`, and `--summary` (`--focus` defaults to `true` on `stage`).

### `ello space list`

List active process leases, managed terminals, and browser tabs in the current Bot Space.

```bash
ello space list --json
```

### `ello space cleanup`

Terminate leased process groups, close their temporary Space tabs, and verify cleanup. Always clean up verification leases before ending a task.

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

`ello browser profiles` is **Dual-Mode** (uses Internal Agent Bridge inside an active Bot run, otherwise falls back to the Public Control-Plane); all other `ello browser` subcommands require the **Internal Agent Bridge**. When the Electron desktop app is online on the local `HostBridge`, `ello browser` drives the visible `BrowserTab` (`WebContentsView`) co-screen; when offline, it automatically falls back to the server's headless browser pool.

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

Capture a DOM/accessibility snapshot with stable element references (`@e1`, `@e2`, ...).

```bash
ello browser snapshot --tab-id 'btab_01...' --delta=true --interactive-only=true --compact=true --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | **Required.** Browser tab ID (`btab_...`) |
| `--delta` | `true` | Emit incremental delta snapshot |
| `--interactive-only` | `true` | Include interactive element references only |
| `--compact` | `true` | Collapse empty container nodes |
| `--selector` | `""` | Optional CSS selector scope |

### `ello browser action`

Execute a single controlled browser action against a tab.

Supported action kinds: `goto`, `click`, `fill`, `type`, `select`, `press`, `scroll`, `hover`, `wait`, `upload`, `dialog`, `eval`, `read`, `screenshot`, `snapshot`.

```bash
ello browser action \
  --tab-id 'btab_01...' \
  --action click \
  --ref '@e12' \
  --expect-url 'http://127.0.0.1:5173/settings' \
  --timeout-ms 15000 \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--tab-id` | `""` | **Required.** Browser tab ID (`btab_...`) |
| `--action` | `""` | **Required.** Browser action kind (see list above) |
| `--url` | `""` | Navigation URL for `goto` |
| `--ref` | `""` | Snapshot element ref (e.g. `@e1`) |
| `--selector` | `""` | CSS selector |
| `--value` | `""` | Text value for `fill` / `type` / `select` |
| `--secret-ref` | `""` | Managed credential handle for `fill` / `type` (prefer over plaintext `--value`) |
| `--key` | `""` | Key name for `press` (e.g. `Enter`) |
| `--expect-url` | `""` | Guard ensuring current page URL matches before acting |
| `--timeout-ms` | `15000` | Action timeout in milliseconds (`100`–`120000`) |

### `ello browser batch`

Execute an ordered JSON array of action steps in one round trip.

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

Resume automation on a browser tab after human intervention (login, MFA/passkey, CAPTCHA, or payment approval) finishes or is cancelled. **Never attempt to bypass CAPTCHAs or authentication gates automatically.**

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
