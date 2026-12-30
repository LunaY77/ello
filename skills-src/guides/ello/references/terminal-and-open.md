# Managed Terminals & Desktop Navigation Reference

Execute non-interactive managed PTY commands, stage dev servers with readiness probes, clean up process leases, and navigate desktop workbench panes safely.

## 1. Run, Read, Wait & Kill Managed Terminals (`ello terminal`)

`ello terminal` manages real OS PTYs on the control plane without interactive TTY handoff. Commands execute asynchronously unless a readiness or exit condition is supplied.

```sh
# Run a command to completion and capture trailing output
ello terminal run --command 'go test -race ./...' --wait-exit --timeout 180 --lines 200

# Start a long-running service and wait for an HTTP 2xx/3xx health probe
ello terminal run \
  --name 'api-dev' --reuse \
  --command 'go run ./cmd/ello-server serve --addr 127.0.0.1:18499' \
  --ready-http 'http://127.0.0.1:18499/healthz' \
  --timeout 30 --lease session --idempotency-key 'term-api-1'

# Read bounded trailing output (paginate with --cursor)
ello terminal read term_01ABC --lines 120

# Wait for exit, port, HTTP probe, or output regex (never poll terminal read in a sleep loop)
ello terminal wait term_01ABC --wait-exit --timeout 120
ello terminal wait term_01ABC --ready-port 5173 --timeout 30
ello terminal wait term_01ABC --ready-regex 'Listening on' --timeout 30

# Stop a managed terminal and release its process tree / lease
ello terminal kill term_01ABC --grace 5
```

- **Strict `--wait-exit` exit-code semantics**:
  - When `--wait-exit` finishes and the child process exits non-zero (`command_ok:false` or `exit_code != 0`), `ello terminal run` and `ello terminal wait` still print the full JSON payload (`command_ok`, `exit_code`, `tail_output`) to `stdout` and exit with CLI exit code **`1`**. Never assume exit `0` without checking.
- **PTY `\r\n` (CRLF) line-ending translation**:
  - Managed PTY output streams undergo OS terminal-driver `\r\n` (CRLF) line-ending translation. When auditing or verifying actual source-file line endings (LF vs CRLF), read the workspace file directly or inspect it with `git diff` / `file` — **never** rely on `cat -A` output captured inside a PTY terminal, which falsely renders LF files as CRLF.
- **Readiness & lease defaults**:
  - Readiness probes: `--ready-port <port>`, `--ready-http <url|/path>`, `--ready-regex <pattern>`, or `--wait-exit`.
  - Lease levels (`--lease`): `run` (auto-reclaimed when the run ends), `session`, `acceptance`, or `manual`.
  - Relative `--cwd` must stay inside your authorized workspace (`..` is rejected with exit `2`).
  - Standalone host shells pass `--bot <bot>` and `--session <sid>` (plus optional `--worktree <wid>`).

## 2. Stage Services, List & Clean Up Leases

Combine server startup, readiness probing, and optional preview registration in one call:

```sh
ello terminal stage \
  --name 'web-preview' --reuse \
  --command 'pnpm dev --port 5173' \
  --ready-http 'http://127.0.0.1:5173' \
  --url 'http://127.0.0.1:5173' \
  --lease session --no-open
```

- Pass `--no-open` when running headless or when the owner did not ask to open a desktop web preview tab.
- Default `--focus` is `false` so staging never steals desktop window focus.

Always inspect and release temporary servers when finished:

```sh
ello terminal list
ello terminal list --all
ello terminal cleanup --lease-id lease_01ABC
ello terminal cleanup --all-owned
```

<!-- capability: desktop-ui -->
## 3. Desktop Workbench Navigation (`ello open`)

A desktop UI client is online. Use `ello open` **only** when the owner explicitly asks to open or jump to a target in the desktop workbench:

```sh
ello open file 'server/biz/app/server.go:120' --worktree wt_01ABC
ello open diff 'server/biz/app/server.go' --worktree wt_01ABC
ello open url 'http://127.0.0.1:5173'
ello open session sess_01ABC
ello open item witem_01ABC
ello open bot developer --tab items
ello open terminal term_01ABC
```

- **Anti-hijack focus rule**:
  - Default `focus=false` navigates the pane quietly in the background without stealing OS window focus.
  - Never pass `--focus` unprompted; inside Agent Runs, the server unconditionally enforces `focus=false`.
- **Input safety**:
  - `ello open file` accepts `<path>[:line]` or `--line <n>` (conflicting line numbers exit `2`; Windows drive letters `C:\foo.go:42` are preserved).
  - `ello open url` permits `http://`, `https://`, and local `.html`/`.htm` previews inside authorized workspaces; `javascript:`, `data:`, and non-HTML local files are rejected with exit `2`.
  - `ello open bot --tab` accepts `chats`, `items`, or `about`.
<!-- /capability -->

## 4. Preview vs External Browser & Desktop GUI Automation

- **Human desktop split-workbench preview**: When you want the owner to preview a local `localhost` dev page or static `.html` report alongside the chat in the desktop split workbench, use `ello open url <url>` (or `ello open file <path>` for workspace files).
- **Web browser automation & Web QA**: When you need logged-in browser automation, form filling, button clicking, page extraction, or Web QA testing, invoke the external **`ego-browser` (`ego-lite`)** Skill / CLI directly.
- **Native desktop GUI automation**: When you need to drive a native desktop GUI application on the host, invoke the external **`cua-driver`** Skill / CLI directly.
