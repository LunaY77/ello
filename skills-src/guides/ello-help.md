# Ello Troubleshooting Guide

Read-only diagnostics and safe recovery procedures for `ello` CLI, `ello-server`, credentials, and workspace boundaries.

## 1. Identify Your Runtime Topology First

Before diagnosing an error, establish which mode the shell is running in:

1. **Standalone host shell**: No Agent Run env vars set. `ello` reads `$ELLO_DATA_DIR/run/server.json` (default `~/.ello`) and `$ELLO_DATA_DIR/api.token` on loopback/UDS endpoints.
2. **Active Agent Run**: Any of `ELLO_RUN_TOKEN`, `ELLO_SESSION_ID`, `ELLO_BOT_ID`, `ELLO_RUN_ID`, `ELLO_RUN_AUTH_FILE`, or `ELLO_ACP_SESSION_ENV_DIR` is set. `ello` operates in Fail-Closed scoped mode (`ert_*`) over loopback/UDS `/v1/` and never touches host `api.token`.
3. **Remote host target**: `--base-url` / `ELLO_URL` points to a non-loopback HTTPS host; requires explicit `--token` or `ELLO_API_TOKEN`.

## 2. Read-Only Diagnostic Triad

Run these three read-only commands first (never guess from stale memory):

```sh
ello version
ello doctor --ping
ello whoami
```

- `ello version`: confirms which binary on `PATH` / `$ELLO_CLI_COMMAND` answered and its version.
- `ello doctor --ping`: inspects `data_dir`, `endpoint`, `run/server.json` discovery (live PID vs stale), credential source/boundary, `/healthz` reachability, and advisory `git` availability.
- `ello whoami`: confirms authenticated role (`local_admin`, `ui_client`, `agent_run`), granted scopes, active Bot/Session/Worktree, and `desktop_online`.

## 3. Data Directory Layout & Log Sanitization

Default data directory is `~/.ello` (overridden by `--data-dir`, `ELLO_DATA_DIR`, or `ELLO_HOME`):

- `run/server.json`: active daemon discovery (`{url, pid, started_at}`, `0600`).
- `api.token` / `connector.key` / `server_identity.json`: owner-only secrets (`0600`) — **never read, print, paste, or share their contents**.
- `ello.db`: SQLite WAL control-plane store (`ello-server` only; never open directly with ad-hoc tools while running).
- `skills/ello/SKILL.md` & `skills/ello-help/SKILL.md`: minimal managed skill stubs materialized on server startup.
- `bots/<bot_id>/{SOUL.md,MEMORY.md,memory/}` and `sessions/<sid>.v4.jsonl`: per-Bot files and append-only transcripts.

When sharing diagnostic output in issues or chat, redact bearer tokens, `ert_*` run tokens, `ello_dev_*` device tokens, API keys, and absolute user paths containing sensitive names.

## 4. Operational Red Line: Never Restart `ello-server` Unprompted

- Do **not** kill, restart, or re-launch `ello-server` on your own — live background runs, PTY leases, and SSE subscribers depend on the running daemon.
- If `ello doctor --ping` shows `CONNECTION_REFUSED` or a stale `server.json` PID, report the exact `base_url`, `data_dir`, and `discovery` fields to the owner so they can start or restart `ello-server` cleanly.

## 5. Common Failure Matrix

| Symptom / Error Code | Root Cause | Safe Resolution |
| :--- | :--- | :--- |
| `CONNECTION_REFUSED` / `SERVER_UNAVAILABLE` | `ello-server` is stopped, listening on another port, or `--data-dir` mismatches | Run `ello doctor --ping`; verify `ELLO_URL` / `ELLO_DATA_DIR` matches the active instance |
| `MISSING_AUTH` in Agent Run | Agent marker env var set without `ELLO_RUN_TOKEN` (Fail-Closed blocks `api.token` fallback) | Clear stale `ELLO_*` Agent env vars in a host shell, or verify run auth inside an active run |
| `HOST_TOKEN_REQUIRED` (exit `3`) | Host-only command invoked inside an Agent Run or with an `ert_*` token | Use scoped Agent commands (`ello whoami`, `ello items`, `ello delegate`, `ello approvals`) |
| `401 UNAUTHORIZED` | URL mistakenly includes `/v1` suffix, or `api.token` belongs to a different `--data-dir` | Ensure `ELLO_URL` is `http://127.0.0.1:18421` (no `/v1`); verify `data_dir` in `ello doctor` |
| `403 SCOPE_FORBIDDEN` / `FORBIDDEN` | Scoped Agent Run lacks permission for target resource or cross-Bot private item | Run `ello whoami` to inspect bound Bot/Session/Scopes; request sharing if cross-Bot |
| `409 REVISION_CONFLICT` / `ETAG_CONFLICT` | Concurrent update changed resource revision or ETag | Re-read resource (`show` / `read`) to obtain current revision/ETag and retry |
| `409 STALE_DISPATCH` | Delegation was reassigned with a newer `dispatch_id` | Stop working on the stale dispatch immediately; do not retry submission |
| `exit 2` (`VALIDATION_ERROR`) | Path traversal `..`, control chars, query/fragment in ID, unknown subcommand/flag, or mutually exclusive flags | Fix command syntax; run `ello <command> --help` or `ello schema` |
| `ello skills install` skipped file | Existing `SKILL.md` is unmanaged or locally edited | Inspect diff; pass `--dry-run` first, or `--force` to back up into `~/.ello/skill-backups/` before replacing |

## 6. Safe `PATH` & Binary Verification

- Prefer `$ELLO_CLI_COMMAND` when exported by `ello-server` inside Agent Runs so the CLI binary matches the running server version.
- Never place untrusted relative directories (such as `.`) on `PATH`, and never point `ELLO_CLI_COMMAND` or `ello skills install --dir` at symlinks or Windows NTFS junctions (both are rejected fail-closed).
- Run `ello skills list` to confirm embedded offline guides match the binary version reported by `ello version`.
