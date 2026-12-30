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
- `ello doctor --ping`: inspects `data_dir`, `endpoint`, `run/server.json` discovery (live PID vs stale), `log_health` (log directory size, `0700`/`0600` permissions, OTLP log export readiness, and 10-minute error/panic totals), credential source/boundary, `/healthz` reachability, and advisory `git` availability.
- `ello whoami`: confirms authenticated role (`local_admin`, `ui_client`, `agent_run`), granted scopes, active Bot/Session/Worktree, and `desktop_online`.

## 3. Data Directory Layout & Log Sanitization

Default data directory is `~/.ello` (overridden by `--data-dir`, `ELLO_DATA_DIR`, or `ELLO_HOME`):

- `run/server.json`: active daemon discovery (`{url, pid, started_at}`, `0600`).
- `api.token` / `connector.key` / `server_identity.json`: owner-only secrets (`0600`) — **never read, print, paste, or share their contents**.
- `ello.db`: SQLite WAL control-plane store (`ello-server` only; never open directly with ad-hoc tools while running).
- `logs/ello-server.jsonl` & `logs/ello-error.jsonl`: rotating operational (`INFO+`) and dedicated error (`ERROR+`) JSONL logs inside a `0700` directory with `0600` files (overridden via `ELLO_LOG_DIR`; rotated `.gz` archives are read transparently by `ello logs`).
- `skills/ello/SKILL.md` & `skills/ello-help/SKILL.md`: minimal managed skill stubs materialized on server startup.
- `bots/<bot_id>/{SOUL.md,MEMORY.md,memory/}` and `sessions/<sid>.v4.jsonl`: per-Bot files and append-only transcripts.

### Offline Log Inspection (`ello logs`, Host-Only)

When investigating failures on the host (including when `ello-server` is stopped), inspect local JSONL logs directly without connecting to the daemon:

```sh
# Tail newest operational entries or filter to the dedicated ERROR+ stream
ello logs --limit 50
ello logs --errors --since 15m

# Correlate all log lines for a failing request using X-Trace-ID / trace_id
ello logs --trace-id <32-hex-trace-id>
ello logs --errors --trace-id <32-hex-trace-id> --since 1h
```

- Supports `--request`, `--run`, `--session`, `--level debug|info|warn|error`, `--event`, `--since <duration|RFC3339>`, `--limit 1..1000` (alias `--tail`), `--cursor`, and `--fields`.
- Rejects symlinks, junctions, and traversal paths fail-closed, and returns `auth.host_token_required` (exit `3`) inside Agent Runs.

When sharing diagnostic output in issues or chat, include the `trace_id` and `request_id` from the flat RFC 9457 `stderr` envelope (or `X-Trace-ID` / `X-Request-ID` HTTP response headers), and redact bearer tokens, `ert_*` run tokens, `ello_dev_*` device tokens, API keys, and absolute user paths containing sensitive names.

## 4. Operational Red Line: Never Restart `ello-server` Unprompted

- Do **not** kill, restart, or re-launch `ello-server` on your own — live background runs, PTY leases, and SSE subscribers depend on the running daemon.
- If `ello doctor --ping` shows connection refused (`common.service_unavailable`, exit `6`) or a stale `server.json` PID, report the exact `base_url`, `data_dir`, and `discovery` fields to the owner so they can start or restart `ello-server` cleanly.

## 5. Common Failure Matrix

All control-plane errors use 34 canonical `domain.reason` codes serialized as flat RFC 9457 JSON (`application/problem+json`) with `origin` (`client` | `system` | `upstream`), `retryable`, `hint`, `trace_id`, and `request_id`:

| Symptom / Error Code | Root Cause | Safe Resolution |
| :--- | :--- | :--- |
| `common.service_unavailable` / `host.unavailable` (exit `6`) | `ello-server` is stopped, draining, listening on another port, target host is offline, or `--data-dir` mismatches | Run `ello doctor --ping`; verify `ELLO_URL` / `ELLO_DATA_DIR` matches the active instance; retry with backoff if draining |
| `401 auth.unauthenticated` in Agent Run (exit `3`) | Agent marker env var set without `ELLO_RUN_TOKEN` (Fail-Closed blocks `api.token` fallback) | Clear stale `ELLO_*` Agent env vars in a host shell, or verify run auth inside an active run |
| `403 auth.host_token_required` (exit `3`) | Host-only command invoked inside an Agent Run or with an `ert_*` token | Use scoped Agent commands (`ello whoami`, `ello items`, `ello delegate`, `ello approvals`) |
| `401 auth.unauthenticated` / `auth.pairing_invalid` (exit `3`) | URL mistakenly includes `/v1` suffix, `api.token` belongs to another `--data-dir`, or pairing code expired | Ensure `ELLO_URL` is `http://127.0.0.1:18421` (no `/v1`); verify `data_dir` in `ello doctor` or mint a fresh pairing code |
| `403 auth.forbidden` / `workspace.path_forbidden` / `common.policy_blocked` (exit `3`) | Scoped Agent Run lacks permission, path escapes workspace sandbox, or hard security guardrail triggered | Run `ello whoami` to inspect bound Bot/Session/Scopes; stay inside authorized workspace roots |
| `409 common.revision_conflict` / `common.resource_busy` (exit `5`) | Concurrent update changed resource revision/ETag or target session/worktree is currently busy | Re-read resource (`show` / `read`) to obtain current revision/ETag, or wait for active operation before retrying |
| `409 common.conflict` / `collab.already_resolved` (exit `5`) | Stale delegation dispatch, unmet closing gate, missing `--offer`/`--yes`, or approval already resolved | Inspect `detail`/`hint`; stop immediately on stale dispatch; refresh item on already resolved |
| `422 common.validation_error` / `common.invalid_request` / `workspace.invalid_path` / `harness.context_overflow` (exit `2`) | Invalid fields, path traversal `..`, control chars, unknown subcommand/flag, or context window full | Fix command syntax (`ello <command> --help` or `ello schema`); run `/compact` on `harness.context_overflow` |
| `429 common.rate_limited` / `common.upstream_rate_limited` / `503 harness.model_unavailable` / `504 common.timeout` (exit `6`) | Rate limit, quota exhaustion, overloaded model, or transient timeout (`retryable: true`) | Honor `retry_after_seconds`, retry with backoff, or switch to a fallback model |
| `502 harness.auth_required` / `connector.auth_error` (exit `3`) | Upstream harness or external connector rejected credentials (does not invalidate Ello session auth) | Sign in to the harness provider or reconnect the external connector in settings |
| `500 common.internal_error` (exit `1`) | Unexpected control-plane internal error (`origin: system`, `retryable: false`) | Capture `trace_id` and `request_id` from `stderr`, run `ello logs --errors --trace-id <trace_id>` on the host (and `ello doctor`), and report without blind retry |
| `ello skills install` skipped file | Existing `SKILL.md` is unmanaged or locally edited | Inspect diff; pass `--dry-run` first, or `--force` to back up into `~/.ello/skill-backups/` before replacing |

## 6. Safe `PATH` & Binary Verification

- Prefer `$ELLO_CLI_COMMAND` when exported by `ello-server` inside Agent Runs so the CLI binary matches the running server version.
- Never place untrusted relative directories (such as `.`) on `PATH`, and never point `ELLO_CLI_COMMAND` or `ello skills install --dir` at symlinks or Windows NTFS junctions (both are rejected fail-closed).
- Run `ello skills list` to confirm embedded offline guides match the binary version reported by `ello version`.
