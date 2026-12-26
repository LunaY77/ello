---
name: ello-help
description: Diagnose and troubleshoot Ello CLI, ello-server discovery, credentials, data directory layout, permissions, and connectivity issues using read-only inspection commands.
---

# Ello Troubleshooting Guide

Use this skill when Ello commands fail to connect, reject credentials, report unexpected scopes, or behave inconsistently across host shells and Agent Runs.

## Load the Live Troubleshooting Manual

- Full diagnostic checklist, topology detection, and safe recovery recipes:
  `ello skills get ello-help`
- Read-only diagnostic baseline:
  `ello version` · `ello doctor --ping` · `ello whoami`

## CLI Resolution & Execution Rules

1. **Resolve the executable strictly (no silent fallback)**:
   - Use `$ELLO_CLI_COMMAND` when set; verify it exists and is executable.
   - Otherwise, if `$ELLO_DEV_REPO_ROOT` is set, run `"$ELLO_DEV_REPO_ROOT/dist/bin/<os>-<arch>/ello"` (or build via `make build`).
   - Otherwise, run `ello` from `PATH`.
   - If the configured binary is missing or fails to launch, report the exact failure instead of silently switching to an unrelated binary.
2. **Reading live manuals (`ello skills get`)**:
   - `ello skills get <topic> [--reference <name>]` prints raw Markdown by default. Do **not** pass `--json` when reading manuals — JSON escaping wastes context tokens.
3. **Shell safety & credential hygiene**:
   - Single-quote shell flag values (`'...'`) so the shell never expands `$(...)`, backticks, or `$VAR`; escape a literal apostrophe as `'\''`.
   - Pass multiline Markdown or JSON via `--body-file`, `--content-file`, `--instruction-file`, `--prompt-file`, `--input-file`, or `--stdin` — never shell heredocs.
   - **Never** print, echo, log, commit, or paste `ELLO_API_TOKEN`, `ELLO_RUN_TOKEN`, `ELLO_INTERNAL_TOKEN`, or `ello token` output.
4. **Error self-healing**:
   - All other `ello` commands emit compact JSON on `stdout` and flat RFC 9457 JSON envelopes on `stderr` (`code`, `detail`, `origin`, `retryable`, `hint`, `trace_id`, `request_id`, `guidance`, `next_actions`). Follow them instead of guessing:
     - `common.service_unavailable` / `host.unavailable` (exit `6`): run `ello doctor --ping` and report connectivity honestly; never restart `ello-server` unprompted.
     - `workspace.path_forbidden` / `common.policy_blocked` (exit `3`): stay inside your bound worktree, bot workspace, or scratch directory.
     - `auth.forbidden` (exit `3`): inspect granted scopes with `ello whoami`.
     - `auth.host_token_required` (exit `3`): command is restricted to host operators outside an Agent Run; use scoped alternatives.
5. **Never steal desktop focus**:
   - Never invoke `ello open` or pass `--focus` unless your owner explicitly asked to open or preview a target in the desktop UI.
