# Ello CLI Live Guide

`ello` is Ello's standalone AX-First control-plane CLI. Every command targets the unified `/v1/` API on Ello's single control-plane listener, emits compact single-line JSON by default, and reports flat RFC 9457 errors (`domain.reason` codes with `origin`, `retryable`, `trace_id`, `request_id`, and `hint`) to `stderr`.

## 1. Unified `/v1/` Auth Model & Fail-Closed Boundaries

- **Endpoint resolution**: `--base-url` > `ELLO_URL` / `ELLO_BASE_URL` > live `$ELLO_DATA_DIR/run/server.json` > `http://127.0.0.1:18421` (data dir defaults to `~/.ello` or `ELLO_DATA_DIR` / `ELLO_HOME`).
- **Host operator mode**: Standalone shells auto-read `$ELLO_DATA_DIR/api.token` on loopback/UDS endpoints (or use `--token` / `ELLO_API_TOKEN` for remote hosts).
- **Agent Run mode (Fail-Closed)**: Whenever any Agent Run marker (`ELLO_RUN_TOKEN`, `ELLO_SESSION_ID`, `ELLO_BOT_ID`, `ELLO_RUN_ID`, `ELLO_RUN_AUTH_FILE`, or ACP session env) is present, `ello` authenticates strictly with the scoped `ert_*` token over loopback/UDS `/v1/` and **never** falls back to disk `api.token`. Missing credentials exit `3`.
- **Host-only guard**: `ello token`, `ello devices`, `ello logs`, `ello events watch`, `ello bot delete`, `ello github policy`, and `ello session list|new|send|stream|stop` reject Agent Run callers immediately with `auth.host_token_required` (exit `3`).
- **Token hygiene**: Never echo `ELLO_API_TOKEN`, `ELLO_RUN_TOKEN`, or `ello token` into outputs, logs, PRs, or memory.

## 2. Quick-Reference High-Frequency Commands

| Intent | Command & Defaults | Guardrails |
| :--- | :--- | :--- |
| Check identity & scopes | `ello whoami` | Shows role, scopes, active Bot/Session/Worktree, and `desktop_online` |
| Diagnose setup & server | `ello doctor --ping` | Read-only check of data dir, `server.json`, `log_health`, token boundary, and `/healthz` |
| Query offline server logs | `ello logs [--errors] [--trace-id <id>] [--since 15m]` | Host-only read of local JSONL logs (`ello-server.jsonl` / `ello-error.jsonl`) without contacting the daemon |
| List visible Bots | `ello bot list --limit 50` | Always check before delegating or claiming a Bot does not exist |
| Track work items | `ello items list` · `ello items create --title '...'` | Defaults: `--priority p2`, `--status planned`; omit `needs_you` (use `ello ask`) |
| Ask owner for decision | `ello ask --question '...' --option '...'` | Plain words only; never put raw IDs or hashes in the question |
| Delegate to peer Bot | `ello delegate start --to <bot> --title '...'` | Prefer `ello delegate wait <id>` or `--wait-timeout` over polling |
| Run managed command | `ello terminal run --command '...' --wait-exit` | Non-zero child exit returns CLI exit code `1` with full JSON output; PTY streams translate LF to `\r\n` (verify file EOLs via direct read, `git diff`, or `file`, never PTY `cat -A`) |
| Read/write memory | `ello memory search '<q>'` · `ello memory write '<topic>' --content-file <f>` | Exactly two scopes: `bot` (default) and `project` |
| Inspect worktrees | `ello worktree ps` · `ello worktree list` | Auto-resolves project (`session -> cwd -> sole project`) |
| Introspect API offline | `ello schema [query]` · `ello api <METHOD> <PATH> [--jq <expr>]` | `schema` works 100% offline; `api` restricts paths to `/v1/*` |

## 3. Core AX Operating Rules

1. **Follow `hint`, `guidance`, and `next_actions`**: Both success payloads and `stderr` flat RFC 9457 error envelopes include actionable recovery hints (`code`, `origin`, `retryable`, `hint`, `trace_id`, `request_id`, `guidance`, `next_actions`, `retry_after_seconds`). Act on them instead of guessing, and include `trace_id` / `request_id` when escalating system errors.
2. **Never poll in `sleep` loops or poll background tasks**:
   - Use event-driven primitives — `ello events watch --once` (host), `ello session send --stream` / `ello session stream` (host), `ello delegate wait <delegation_id>`, `ello wait create`, `ello mail ask --wait`, `ello ask --wait`, or `ello terminal wait`.
   - **AGY background command rule**: If any `ello` command is moved into a background task by the host command runner due to duration, **end the current turn immediately (stop calling tools)** and wait for the system's background completion notification. **Never** create a `schedule` timer or call `manage_task` in a loop to poll for completion (polling multiplies tool steps and causes wasted empty wakeups across turns).
3. **Keep payloads bounded**:
   - Output is hard-capped at **16 KiB**. When `"truncated":true`, follow `next_cursor` and `next_command`, or narrow output with `--fields id,title,status` (dot paths supported).
   - Pass multiline Markdown via `--body-file` / `--content-file` / `--instruction-file` / `--prompt-file` / `--stdin`, never shell heredocs. Single-quote flag values (`'\''` for apostrophes).
4. **Plan & retry safely**:
   - Pass `--dry-run` on any mutating command to validate locally and inspect the planned HTTP request JSON with zero network calls.
   - Pass `--idempotency-key <key>` on write/send/create commands (`items create`, `mail send`, `delegate start`, `session send`, `terminal run`, `api`, etc.) for safe retries.
5. **Respect 7 semantic exit codes**:
   - `0` OK · `1` non-retryable internal/runtime/`session.run_cancelled`/subcommand failure · `2` validation/`common.invalid_request`/`common.method_not_allowed`/`harness.context_overflow`/unknown command/untrusted input · `3` auth/scope/policy (`auth.*`, `common.policy_blocked`, `workspace.path_forbidden`, `connector.auth_error`, `harness.auth_required`, `harness.policy_violation`) · `4` `common.not_found` · `5` conflict (`409` `common.conflict`/`common.revision_conflict`/`common.resource_busy`/`common.idempotency_conflict`/`collab.already_resolved`) or missing safety flag (`--yes` / `--force` / `--offer`) · `6` retryable transient/rate-limit/unavailable/timeout (`429`/`502`/`503`/`504`: `common.rate_limited`, `common.upstream_rate_limited`, `common.upstream_error`, `common.service_unavailable`, `common.timeout`, `session.stop_unknown`, `harness.model_unavailable`, `harness.execution_error`, `host.unavailable`).
6. **Safety guards on destructive actions**: `ello` never prompts interactively on `stdin`. Destructive mutations require explicit flags (`--yes`, `--force`, `--offer`, `--expected-revision`).

## 4. Offline Schema Discovery & Raw `/v1/` Calls

When a task needs an endpoint or field not covered by a dedicated subcommand, combine `ello schema` (100% offline embedded OpenAPI spec) with `ello api`:

```sh
# 1. Search routes or inspect a schema definition offline (cycle-safe $ref expansion)
ello schema items --limit 10
ello schema WorkItemView

# 2. Validate a request without network calls, then execute with --jq projection
ello api POST /v1/items -d '{"title":"Audit"}' --idempotency-key 'audit-1' --dry-run
ello api GET /v1/bots --jq '.items | map({id, name, role})'
```

- `--jq` uses pure-Go `gojq` and is mutually exclusive with `--fields`.
- `ello api` strictly permits `/v1/*` paths only (query params go in `-q key=value`, never embedded in `<PATH>`). Never pass `Authorization` or `X-Ello-*` headers via `-H`.

<!-- capability: desktop-ui -->
## 5. Desktop Workbench Navigation & Preview (`ello open`)

A desktop UI client is online. Use `ello open` when the owner asks to preview a local `localhost` frontend page, static `.html` report, source file, diff, session, item, Bot, or terminal in the desktop split workbench:

```sh
ello open file 'server/biz/app/server.go:120' --worktree wt_123
ello open item witem_123
ello open url 'http://127.0.0.1:5173'
```

- **Never steal focus**: Default `focus=false` navigates quietly in the background. Inside Agent Runs, the server unconditionally enforces `focus=false` even if `--focus` is passed.
- When headless (`desktop_online: false`), `ello open` returns immediately with `ack_status:"no_gui_connected"` without blocking or launching Electron.
<!-- /capability -->

## 6. Web & Desktop GUI Automation Boundary

- **Human split-workbench preview**: To open a local `localhost` page or `.html` report in the owner's desktop split workbench for human viewing, use `ello open url <url>` (or open a workspace path with `ello open`; see `--reference terminal-and-open`).
- **Web browser automation & QA**: For logged-in web automation, form interaction, page data extraction, or Web QA testing, invoke the external **`ego-browser` (`ego-lite`)** Skill / CLI directly.
- **Native desktop GUI automation**: For native desktop GUI application automation, invoke the external **`cua-driver`** Skill / CLI directly.

## 7. Reference Manuals (Load On Demand)

Load only the topic reference needed for your current task using `ello skills get ello --reference <topic>` (raw Markdown, do not pass `--json`):

| Topic (`--reference`) | When to load |
| :--- | :--- |
| `bots-and-sessions` | Creating/listing/deleting Bots, proposing `SOUL.md` edits, inspecting or messaging sessions (`--behavior`, `--stream`) |
| `items-and-decisions` | Managing flat work items, progress/comments/shares, item artifact storage, `ello ask` decision cards, and `ello approvals` |
| `mail-and-delegate` | Sending/replying to peer Bot mail (`status` silent rule) and running `ello delegate` fan-out or batch delegation |
| `terminal-and-open` | Running/waiting/killing/staging managed PTY terminals (`--wait-exit` semantics), desktop `ello open` split-workbench preview, and external `ego-browser` / `cua-driver` routing |
| `memory-worktree-github` | Managing `bot`/`project` scoped memory, Git worktree leases/handovers, and GitHub PR snapshots, audit logs, and policy |
| `automations-and-events` | Creating/running scheduled or event automations, GitHub PR watches (`watch-pr`/`unwatch`), persistent `ello wait` rules, `ello events watch` NDJSON streams, and host `devices`/`token` |
