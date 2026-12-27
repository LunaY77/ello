---
name: ello
description: Operate the Ello control-plane and multi-Bot workbench via the standalone `ello` CLI. Use when managing Bots, sessions, work items, approvals, cross-Bot mail or delegations, managed PTY terminals, desktop split-workbench preview (`ello open`), scoped memory, Git worktrees, automations, waits, events, or GitHub PRs.
---

# Ello CLI

Ello separates a stateful control-plane daemon (`ello-server`) from the standalone AX-First `ello` CLI. The live command manual ships inside the `ello` binary itself so instructions stay synchronized with the exact binary you invoke.

## Load the Live Manual

- Overview, auth model, AX contracts, and topic router:
  `ello skills get ello`
- Deep domain recipes (on demand):
  `ello skills get ello --reference <topic>` (`ello skills get ello --references` lists topics)
- Offline `/v1/` OpenAPI route and schema lookup:
  `ello schema [query]`

<!-- include: _shared/cli-resolution.md -->
