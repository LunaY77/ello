---
name: ello-space
description: Control the current Bot Space workbench via `ello space` (staged dev servers with real TCP/HTTP/regex probes, right-split browser/file tabs, and PGID lease cleanup).
---

# Ello Space Workbench CLI

Use `ello space` to proactively stage running previews, open workspace files or local `.html` prototypes in the right split, and manage temporary server lifecycles with PGID leases.

## Commands

- Atomic stage (start server -> wait for real TCP/HTTP/regex readiness -> open right-split built-in browser; auto-rolls back PGID on failure):
  `ello space stage --cmd "python3 -m http.server 8123" --wait-port 8123 --wait-http / --url "http://127.0.0.1:8123" --lease run --json`
- Run managed terminal process with real probes:
  `ello space terminal run --cmd "<shell>" --name "<label>" [--reuse] [--wait-port <port>] [--wait-http <url_or_path>] [--wait-pattern '<regex>'] [--lease run|session|acceptance|manual] [--focus] --json`
- Open built-in browser in right split (`http(s)://` or a local `.html` inside a **bound project worktree outside `ELLO_HOME`**):
  `ello space browser open "<url_or_local_html_path>" --split right --reuse-origin --json`
  - **Desktop security boundary**: `file://` navigation under `ELLO_HOME` (including `$ELLO_CHAT_SCRATCH_DIR` and bot home workspaces) is blocked (HTTP `422`). For `$ELLO_CHAT_SCRATCH_DIR/*.html`, embed inline with `::ello-visual{file="..."}`; for home-workspace HTML, serve via `ello space stage` over loopback HTTP or write into a bound project worktree.
- Open workspace file (with optional line reveal flash or source/diff/preview view):
  `ello space file open "<path>" [--line <n>] [--mode source|diff|preview] --split right --json`
- List active owned leases & staged processes:
  `ello space list --json`
- Clean up owned leases by PGID (verifies `stop_verdict`, never uses `pkill`/`killall`):
  `ello space cleanup --lease "<lease_id>" --json` or `ello space cleanup --all-owned --json`

## Lease Levels

- `run` (default): automatically kills the PGID process group as soon as the current run finishes.
- `session`: kept alive while the conversation is active; reclaimed on session archive/delete.
- `acceptance`: kept alive for human review; reclaimed when the linked WorkItem is done/cancelled or after 2h idle TTL.
- `manual`: kept alive until explicit cleanup or app shutdown.
