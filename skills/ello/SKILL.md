---
name: ello
description: Operate the Ello control-plane and multi-Bot workbench via the standalone `ello` CLI. Use when checking Ello health or Bots, creating/updating/commenting/deleting Work Items, sending or cancelling Needs You decision cards, proposing SOUL.md diff edits, coordinating peer Bots with Mail or Swarm, managing leased Space terminals/files/browsers, automating managed browser tabs, listing/reading/writing/deleting scoped Memory, managing isolated Git worktrees, creating/running/inspecting automated Workflows, or inspecting/watching/auditing GitHub PRs.
---

# Ello CLI Skill

Ello is a headless-first multi-Agent development workbench built around three layers:

- **`ello-server` (control-plane daemon)**: The single stateful kernel exposing `/v1/*` REST APIs, Global/Session SSE streams, SQLite persistence, and the local-only Internal Agent Bridge (`/internal/v1/*`). Server administration (`serve`, `db migrate`, offline SQLite recovery) belongs exclusively to `ello-server`.
- **`ello` (standalone CLI)**: A zero-server-dependency control-plane and Agent client binary communicating over loopback HTTP, HTTPS, or `unix://` sockets. Designed for both human operators and external/internal Agents (Claude Code, Codex, Antigravity, Cursor, and Ello Bots).
- **Desktop / Web UI (Electron + React)**: A thin live projection over `ello-server` sharing the same contracts and state.

## Core Objects

| Concept | Purpose |
| --- | --- |
| **Bot** | Named autonomous agent (single plain name, never `@`-prefixed) with an engine (`native`, `claude`, `codex`, `agy`), model/effort defaults, permission mode, connectors, and a human-approved `SOUL.md` persona (`ello bot soul show\|propose-edit`). |
| **Session** | Conversation thread owned by a Bot across five categories: `Home` (persistent primary chat), `Project` (topic or workspace session), `Delegation` (isolated cross-Bot or self-delegated mail/Swarm session), `Workflow` (scheduled or event-triggered automation run), and `btw` (ephemeral right-split side-chat fork mergeable back into its parent session). |
| **Work Item** | Tracked deliverable (`planned`, `in_progress`, `needs_you`, `waiting`, `done`, `cancelled`) with optimistic revision control, up to 3 tree levels, `dependencies`, comments/progress checkpoints, attachments, and cross-Bot sharing. |
| **Needs You Card** | Interactive owner decision prompt emitted via `ello ask [--item <item_id>]`, atomically bound to an existing or auto-created `needs_you` Work Item, listable across states and cancellable via `ello ask cancel`. |
| **Memory** | Two-tier scoped durable Markdown topics (`bot` and `project`; cross-Bot global user rules live in `RULES.md`, while `MEMORY.md` is a system-maintained read-only index) with list/search/read/write/delete and optimistic revision checks. |
| **Mail & Swarm** | Persistent peer-Bot mailbox (`ello mail`) with silent status delivery, three-stage delivery visibility (`pending -> queued -> consumed`), and live-steer wakeup, plus fenced multi-Bot task dispatch, synchronous slot-releasing waiting (`ello swarm wait`), verification, cancellation, and orphan recovery (`ello swarm`). |
| **Space Workbench** | Leased PTY terminals (`run`/`read`/`wait`/`kill` with `command_ok` and `ack_status`), workspace file panes, embedded/managed browser previews, and `list [--all]` / `cleanup` (`ello space`) with automatic lease reconciliation on exit or cleanup. |
| **Managed Browser** | Profile-scoped controlled browser tabs (`ello browser`) driving the online Electron desktop `BrowserTab` via `HostBridge` (with headless fallback), default recent-tab `snapshot`/`screenshot`, actions (including `--out` PNG export and native `dialog` handling), batches, and human handoff resume. |
| **Worktree** | Isolated Git worktrees with exclusive or read-only leases, Bot ownership handover, and automatic multi-project listing even in unbound sessions (`ello worktree`). |
| **Workflow** | Scheduled (`cron`, `interval`), event-driven (`event`), and on-demand (`manual`) automations with live harness guardrail introspection (`ello workflow constraints`), immediate pipeline verification (`ello workflow run`), `last_run_at`, deterministic `delivery_reason`, and redacted `output_preview` / `output_summary` (`ello workflow`). |
| **GitHub Connector & Audit** | ETag-cached PR snapshots (`owner/repo#number` shorthand), bounded one-shot PR watches, per-Bot credential access policy (`all` / `allowlist`), and invocation audit queries (`ello github`). |

## Safety, Credentials, and Invocation Conventions

1. **JSON output by default**: `ello` defaults to `--json` (`--text` switches to plain tabular/KV output). Pass `--json` explicitly in Agent commands so output parsing stays unambiguous.
2. **Single-quote shell arguments**: Wrap flag values in single quotes (`'...'`) to prevent unintended shell expansion (`$(...)`, backticks, `$VAR`). Escape literal apostrophes inside single quotes as `'\''`.
3. **Strict token hygiene**:
   - **Never** print, echo, commit, log, or paste `ELLO_API_TOKEN`, `ELLO_TOKEN`, `ELLO_RUN_TOKEN`, `ELLO_INTERNAL_TOKEN`, or `ello token` output into replies, issues, PRs, or Memory.
   - Prefer environment variables, `ELLO_RUN_AUTH_FILE`, or the AGY per-session `ELLO_ACP_SESSION_ENV_DIR` (`$ELLO_HOME/run/acp-sessions/<ANTIGRAVITY_CONVERSATION_ID>.json`) over `--token` / `--internal-token` flags so credentials do not appear in process listings.
   - `ello --help` resolves token environment variables lazily and never prints bearer tokens in help output.
4. **Multiline and structured inputs**: For JSON payloads (`--payload-json`, `--spec-json`, `--result-json`, `--steps-json`, `--verification-policy`), wrap compact JSON in single quotes. Prefer file or stdin channels for multiline Markdown (`ello memory write --content-file` / `--stdin`, `ello items comment --body-file`, `ello bot soul propose-edit --content-file`, `ello swarm submit --handoff-file`, `ello swarm spawn --stdin-jsonl` / `--stdin-lines`).
5. **Respect transport, host-only, and workspace boundaries**:
   - **Public Control-Plane / Host-Token Only** (`--base-url`, resolves `--base-url` > `ELLO_URL` / `ELLO_BASE_URL` > live `$ELLO_DATA_DIR/run/server.json` > `http://127.0.0.1:18421`; auto-reads local `api.token` only on local endpoints outside an Agent Bridge run): `version`, `token`, `config check`, `doctor`, `devices`, `session list` (alias `sessions list`), `session delegations`, `bot delete`, `github policy show|set` (calling host-only commands such as `bot delete` or `github policy` with an internal `ELLO_RUN_TOKEN` fails with `HOST_TOKEN_REQUIRED` / HTTP `403`).
   - **Dual-Mode** (uses Internal Agent Bridge when running inside a scoped Agent session without explicit public credentials or when `--internal-url`/`--internal-token` is passed, otherwise falls back to Public Control-Plane): `bot list`, `items list|show|create|update|done|comment|progress|attachment get|delete`, `workflow constraints|list|show|create|update|enable|disable|run|runs|run-show|delete`, `worktree list`, `browser profiles`, `github audit`.
   - **Internal Agent Bridge** (requires local-only `ELLO_INTERNAL_URL` + `ELLO_RUN_TOKEN`/`ELLO_INTERNAL_TOKEN`, `ELLO_RUN_AUTH_FILE`, or `ELLO_ACP_SESSION_ENV_DIR` + `ANTIGRAVITY_CONVERSATION_ID`): `whoami`, `session show`, `bot create --offer`, `bot offer status|list|cancel`, `bot soul show|propose-edit`, `items share|unshare`, `ask`, `ask list|cancel`, `mail *`, `swarm *`, `space *`, `browser tabs|open|snapshot|screenshot|action|batch|close|handoff-resume`, `memory *`, `worktree create|handover|release`, `github status|pr-view|watch-pr|unwatch`.
   - **Never edit `SOUL.md` directly on disk**: Always inspect via `ello bot soul show` and propose changes via `ello bot soul propose-edit`, so the owner approves the Unified Diff card and `ello-server` writes atomically.
   - If running outside an active Ello Bot run or without a bound project/worktree, verify first with `ello whoami --json` (inside a run) or `ello doctor --json`, and report missing bridge/workspace bindings honestly — never fabricate IDs.
6. **Bundled skill distribution**: `ello-server` materializes this skill directory automatically at `$ELLO_HOME/skills/ello/` (`SKILL.md` and `references/*.md`) on startup so unbound Bots can always read the full reference from the exact path injected in `## Tools`.

## Global Flags

| Flag | Default | Env Fallback | Notes |
| --- | --- | --- | --- |
| `--base-url` | `http://127.0.0.1:18421` | `ELLO_URL`, `ELLO_BASE_URL` | Control-plane `http://`, `https://`, or `unix://` endpoint (auto-discovers live `$ELLO_DATA_DIR/run/server.json` before fallback) |
| `--token` | `""` | `ELLO_TOKEN`, `ELLO_API_TOKEN` | Control-plane bearer token (auto-reads local `api.token` on local endpoints outside Agent runs) |
| `--internal-url` | `""` | `ELLO_INTERNAL_URL`, `ELLO_BRIDGE_URL` | Local-only Agent Bridge loopback HTTP or `unix://` endpoint |
| `--internal-token` | `""` | `ELLO_INTERNAL_TOKEN`, `ELLO_RUN_TOKEN` | Agent Bridge bearer token (or via `ELLO_RUN_AUTH_FILE` / `ELLO_ACP_SESSION_ENV_DIR` + `ANTIGRAVITY_CONVERSATION_ID`) |
| `--data-dir` | `~/.ello` | `ELLO_DATA_DIR`, `ELLO_HOME` | Local Ello data directory containing `api.token` and `run/server.json` |
| `--json` | `true` | — | Emit machine-readable JSON |
| `--text` | `false` | — | Emit plain tabular/KV text (overrides `--json`) |

## Task Routing & Reference Guides

Load the focused guide for your task before running deep subcommands:

| When you need to... | Commands | Read |
| --- | --- | --- |
| Inspect Bot/session identity, list sessions or delegated workers, check local setup, list/propose/delete Bots, read or propose `SOUL.md` edits, track/comment/attach/share/delete Work Items, or send/list/cancel Needs You decisions | `whoami`, `session show\|list\|delegations` (`sessions list\|delegations`), `doctor`, `config check`, `devices`, `bot list\|create --offer\|offer status\|list\|cancel\|soul show\|propose-edit\|delete`, `items list\|show\|create\|update\|done\|comment\|progress\|attachment get\|share\|unshare\|delete`, `ask`, `ask list\|cancel` | [references/bots-and-items.md](references/bots-and-items.md) |
| Message peer Bots or fan out, wait on, submit, review, complete, and cancel Swarm tasks | `mail send\|ask\|inbox\|reply`, `swarm spawn\|status\|wait\|reassign\|submit\|review\|complete\|cancel` | [references/mail-and-swarm.md](references/mail-and-swarm.md) |
| Run/read/wait/kill leased Space terminals, open files/previews, stage dev servers, or automate managed browser tabs (including default recent-tab `snapshot`/`screenshot` and native dialogs) | `space terminal run\|read\|wait\|kill`, `space file\|browser\|stage\|list\|cleanup`, `browser profiles\|open\|tabs\|snapshot\|screenshot\|action\|batch\|close\|handoff-resume` | [references/space-and-browser.md](references/space-and-browser.md) |
| List/search/read/write/delete two-tier (`bot` / `project`) Memory, manage isolated Git worktrees, or inspect/watch/audit GitHub PRs and Bot policies | `memory list\|search\|read\|write\|delete`, `worktree list\|create\|handover\|release`, `github status\|pr-view\|watch-pr\|unwatch\|audit\|policy show\|set` | [references/memory-and-worktree.md](references/memory-and-worktree.md) |
| Inspect harness cadence constraints (`900s` safety guardrail), manage scheduled/event/manual workflows, run on-demand tests, and inspect run `delivery_reason` and redacted `output_summary` | `workflow constraints\|list\|show\|create\|update\|enable\|disable\|run\|runs\|run-show\|delete` | [references/workflows.md](references/workflows.md) |
