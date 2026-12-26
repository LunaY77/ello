# Controlled Browser Automation Reference

Drive managed browser profiles and tabs via `ello browser`. When Electron desktop is connected over `HostBridge`, actions execute live inside the desktop browser tab; otherwise the control plane falls back to its headless pool.

## 1. Profiles, Tabs & Opening Pages

```sh
# List browser profiles (optional --scope-kind global|bot|project)
ello browser profiles

# Open a URL (auto-selects the single or default profile when --profile-id is omitted)
ello browser open 'http://127.0.0.1:5173' --title 'Local Preview'

# Inspect open tabs (filter by --session-id or --project-id)
ello browser tabs
```

- Default initial URL for `ello browser open` is `about:blank` if omitted. Do not pass both positional `<url>` and `--url`.

## 2. Snapshots & Screenshots (Default Recent Tab)

`snapshot` and `screenshot` default `--tab-id` to the current session's most recently active open tab when omitted:

```sh
# Incremental interactive accessibility snapshot (defaults: --delta=true, --interactive-only=true, --compact=true)
ello browser snapshot
ello browser snapshot --tab-id btab_01ABC --selector 'main'

# Export PNG screenshot directly to disk (returns compact metadata JSON instead of giant base64)
ello browser screenshot --out '/tmp/page.png' --expect-url 'http://127.0.0.1:5173'
```

- Always prefer `--out <path>` on `screenshot` (or `action --action screenshot`) so base64 image bytes do not overflow the 16 KiB output budget.
- Pass `--expect-url <url>` whenever a redirect or stale tab would invalidate an assertion.

## 3. Single Actions & Atomic Batches

Reference interactive elements using snapshot handles (`@e1`, `@e2`, ...) or CSS `--selector`:

```sh
# Single actions: goto | click | fill | type | press | scroll | screenshot | ...
# (Native dialog prompts and file uploads hand off to desktop human takeover; see Section 4)
ello browser action --tab-id btab_01ABC --action click --ref '@e12' --timeout-ms 15000
ello browser action --tab-id btab_01ABC --action fill --ref '@e4' --value 'search term'
ello browser action --tab-id btab_01ABC --action press --key 'Enter'

# Credential-safe fill using an opaque secret handle (never put raw passwords on the command line)
ello browser action --tab-id btab_01ABC --action fill --ref '@e5' --secret-ref 'sec_login_pw'

# Multi-step batch (default --bail=true stops on first failure)
ello browser batch --tab-id btab_01ABC \
  --steps-json '[{"action":"click","ref":"@e3"},{"action":"fill","ref":"@e4","value":"hello"},{"action":"press","key":"Enter"}]'
```

- **Exit-code semantics**: Failed `browser action` or `browser batch` calls emit the diagnostic JSON and exit with CLI exit code **`1`**.
- **Timeout range**: `--timeout-ms` defaults to `15000` (range `100–120000`).

## 4. Human Handoff, Restricted Flows & Closing Tabs

- **Be honest about gated pages**: Never attempt to bypass logins, 2FA prompts, CAPTCHAs, anti-bot challenges, payment confirmations, or desktop-restricted native dialogs. Pause automation, notify the owner clearly which tab needs manual completion, and wait for their confirmation before resuming:

```sh
# Resume after the owner finishes manual intervention (action: completed | cancel)
ello browser handoff-resume --tab-id btab_01ABC --action completed --note 'Owner completed sign-in'

# Close tabs when finished so profile sessions stay tidy
ello browser close --tab-id btab_01ABC
```

- Never pass `--force` on `ello browser close` unless explicitly reclaiming a stuck tab allowed by server ownership policy.
