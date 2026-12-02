---
name: ello-memory
description: Search, read, and update scoped Ello memory topics through the local `ello memory` CLI.
---

# Ello Memory CLI

Run each command as a single simple command (no pipes, redirection, or shell chaining). All commands return JSON.

## Commands

- Search memory:
  `ello memory search --query "<keywords>" [--scope bot|project|personal] [--limit 10] --json`
- Read one topic (returns current `revision`):
  `ello memory read --topic "<topic>" [--scope bot|project|personal] --json`
- Write or update a topic (pass `--expected-revision` for optimistic locking):
  `ello memory write --topic "<topic>" --content "<markdown>" [--expected-revision "<rev>"] [--scope bot|project|personal] --json`

## Rules

- Default `--scope` is `bot`.
- Always read before overwriting an existing topic and pass `--expected-revision`.
- On `ok: false`, inspect `error_code` and `usage_hint` to fix arguments directly.
