---
name: ello
description: Operate the Ello control-plane and multi-Bot workbench via the standalone `ello` CLI. Use when checking Ello health or Bots, creating/updating Work Items, sending Needs You decision cards, coordinating peer Bots with Mail or Swarm, staging leased Space terminals/files/browsers, automating managed browser tabs, reading or writing scoped Memory, managing isolated Git worktrees, or watching GitHub PRs.
---

# Ello CLI Skill

Ello is a headless-first multi-Agent development workbench built around three layers:

- **`ello-server` (control-plane daemon)**: The single stateful kernel exposing `/v1/*` REST APIs, Global/Session SSE streams, SQLite persistence, and the local-only Internal Agent Bridge (`/internal/v1/*`). Server administration (`serve`, `db migrate`, offline SQLite recovery) belongs exclusively to `ello-server`.
- **`ello` (standalone CLI)**: A zero-server-dependency control-plane and Agent client binary communicating over loopback HTTP, HTTPS, or `unix://` sockets. Designed for both human operators and external/internal Agents (Claude Code, Codex, Antigravity, Cursor, and Ello Bots).
- **Desktop / Web UI (Electron + React)**: A thin live projection over `ello-server` sharing the same contracts and state.

## Core Objects

| Concept | Purpose |
| --- | --- |
| **Bot** | Named autonomous agent (single plain name, never `@`-prefixed) with an engine (`native`, `claude`, `codex`, `agy`), model/effort defaults, tool allowlist, and connectors. |
| **Session** | Conversation thread owned by a Bot across five categories: `Home` (persistent primary chat), `Project` (topic or workspace session), `Delegation` (isolated cross-Bot or self-delegated mail/Swarm session), `Workflow` (scheduled or event-triggered automation run), and `btw` (ephemeral right-split side-chat fork mergeable back into its parent session). |
| **Work Item** | Tracked deliverable (`planned`, `in_progress`, `needs_you`, `waiting`, `done`, `cancelled`) with optimistic revision control, up to 3 tree levels, and dependencies. |
| **Needs You Card** | Interactive owner decision prompt emitted via `ello ask [--item <item_id>]`, atomically bound to an existing or auto-created `needs_you` Work Item. |
| **Memory** | Two-tier scoped durable Markdown topics (`bot` and `project`; cross-Bot global user rules live in `RULES.md`, while `MEMORY.md` is a system-maintained read-only index) with optimistic revision checks. |
| **Mail & Swarm** | Persistent peer-Bot mailbox (`ello mail`) and fenced multi-Bot task dispatch/verification (`ello swarm`). |
| **Space Workbench** | Leased PTY terminals, workspace file panes, and embedded browser previews (`ello space`) with deterministic lease cleanup. |
| **Managed Browser** | Profile-scoped controlled browser tabs (`ello browser`) driving the online Electron desktop `BrowserTab` via `HostBridge` (with headless fallback), snapshots, actions, batches, and human handoff resume. |
| **Worktree** | Isolated Git worktrees with exclusive or read-only leases and Bot ownership handover (`ello worktree`). |
| **GitHub Watch** | ETag-cached PR snapshots and bounded one-shot PR watches (`ello github`). |

## Safety, Credentials, and Invocation Conventions

1. **JSON output by default**: `ello` defaults to `--json` (`--text` switches to plain tabular/KV output). Pass `--json` explicitly in Agent commands so output parsing stays unambiguous.
2. **Single-quote shell arguments**: Wrap flag values in single quotes (`'...'`) to prevent unintended shell expansion (`$(...)`, backticks, `$VAR`). Escape literal apostrophes inside single quotes as `'\''`.
3. **Strict token hygiene**:
   - **Never** print, echo, commit, log, or paste `ELLO_API_TOKEN`, `ELLO_TOKEN`, `ELLO_RUN_TOKEN`, `ELLO_INTERNAL_TOKEN`, or `ello token` output into replies, issues, PRs, or Memory.
   - Prefer environment variables or `ELLO_RUN_AUTH_FILE` over `--token` / `--internal-token` flags so credentials do not appear in process listings.
   - `ello --help` resolves token environment variables lazily and never prints bearer tokens in help output.
4. **Multiline and structured inputs**: For JSON payloads (`--payload-json`, `--spec-json`, `--result-json`, `--steps-json`), wrap compact JSON in single quotes. Use file or stdin channels where supported (`ello swarm submit --handoff-file`, `ello swarm spawn --stdin-jsonl` / `--stdin-lines`).
5. **Respect transport and workspace boundaries**:
   - **Public Control-Plane** (`--base-url`, resolves `--base-url` > `ELLO_URL` / `ELLO_BASE_URL` > live `$ELLO_DATA_DIR/run/server.json` > `http://127.0.0.1:18421`; auto-reads local `api.token` only on local endpoints outside an Agent Bridge run): `version`, `token`, `config check`, `doctor`, `devices`.
   - **Dual-Mode** (uses Internal Agent Bridge when configured, otherwise falls back to Public Control-Plane): `bot list`, `items list|show|create|update|done`, `worktree list`, `browser profiles`.
   - **Internal Agent Bridge** (requires local-only `ELLO_INTERNAL_URL` + `ELLO_RUN_TOKEN`/`ELLO_INTERNAL_TOKEN` or `ELLO_RUN_AUTH_FILE`): `whoami`, `session show`, `bot create --offer`, `bot offer status`, `items share`, `ask`, `ask list`, `mail *`, `swarm *`, `space *`, `browser tabs|open|snapshot|action|batch|close|handoff-resume`, `memory *`, `worktree create|handover|release`, `github *`.
   - If running outside an active Ello Bot run or without a bound project/worktree, verify first with `ello whoami --json` (inside a run) or `ello doctor --json`, and report missing bridge/workspace bindings honestly — never fabricate IDs.
6. **Bundled skill distribution**: `ello-server` materializes this skill directory automatically at `$ELLO_HOME/skills/ello/` (`SKILL.md` and `references/*.md`) on startup so unbound Bots can always read the full reference from the exact path injected in `## Tools`.
7. **Workflow automation note**: There is currently **no `ello workflow` CLI subcommand**. Manage workflows through the HTTP control-plane API (`/v1/workflows`) or the Ello desktop UI.

## Global Flags

| Flag | Default | Env Fallback | Notes |
| --- | --- | --- | --- |
| `--base-url` | `http://127.0.0.1:18421` | `ELLO_URL`, `ELLO_BASE_URL` | Control-plane `http://`, `https://`, or `unix://` endpoint (auto-discovers live `$ELLO_DATA_DIR/run/server.json` before fallback) |
| `--token` | `""` | `ELLO_TOKEN`, `ELLO_API_TOKEN` | Control-plane bearer token (auto-reads local `api.token` on local endpoints) |
| `--internal-url` | `""` | `ELLO_INTERNAL_URL`, `ELLO_BRIDGE_URL` | Local-only Agent Bridge loopback HTTP or `unix://` endpoint |
| `--internal-token` | `""` | `ELLO_INTERNAL_TOKEN`, `ELLO_RUN_TOKEN` | Agent Bridge bearer token (or via `ELLO_RUN_AUTH_FILE`) |
| `--data-dir` | `~/.ello` | `ELLO_DATA_DIR`, `ELLO_HOME` | Local Ello data directory containing `api.token` and `run/server.json` |
| `--json` | `true` | — | Emit machine-readable JSON |
| `--text` | `false` | — | Emit plain tabular/KV text (overrides `--json`) |

## Task Routing & Reference Guides

Load the focused guide for your task before running deep subcommands:

| When you need to... | Commands | Read |
| --- | --- | --- |
| Inspect your Bot/session identity, check local setup, list or propose Bots, track or share Work Items, or ask the owner for a decision | `whoami`, `session show`, `doctor`, `config check`, `devices`, `bot list`, `bot create --offer`, `bot offer status`, `items`, `ask`, `ask list` | [references/bots-and-items.md](references/bots-and-items.md) |
| Message peer Bots or fan out, submit, review, and complete Swarm tasks | `mail send\|ask\|inbox\|reply`, `swarm spawn\|status\|reassign\|submit\|review\|complete` | [references/mail-and-swarm.md](references/mail-and-swarm.md) |
| Launch leased Space terminals, open files/previews, stage dev servers, or automate managed browser tabs | `space terminal\|file\|browser\|stage\|list\|cleanup`, `browser profiles\|open\|tabs\|snapshot\|action\|batch\|close\|handoff-resume` | [references/space-and-browser.md](references/space-and-browser.md) |
| Search/read/write two-tier (`bot` / `project`) Memory, manage isolated Git worktrees, or inspect/watch GitHub PRs | `memory search\|read\|write`, `worktree list\|create\|handover\|release`, `github status\|pr-view\|watch-pr\|unwatch` | [references/memory-and-worktree.md](references/memory-and-worktree.md) |
