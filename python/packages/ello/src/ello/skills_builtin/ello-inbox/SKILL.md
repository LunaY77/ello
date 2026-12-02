---
name: ello-inbox
description: Ask the user a structured decision question via Ello Inbox using `ello ask`.
---

# Ello Inbox Ask CLI

Run as a single simple command (no pipes, redirection, or shell chaining). Returns JSON.

## Command

```bash
ello ask --question "<question>" [--option "<Option A>" --option "<Option B>"] [--recommended "<Option A>"] [--wait] [--timeout 300] --json
```

## Rules

- Use `--wait` when you need the user's choice before continuing; Ello automatically releases and reacquires the LLM concurrency slot while waiting.
- Omit `--wait` to post a non-blocking inbox item (`status: "pending"`).
- `--recommended` must exactly match one of the provided `--option` values.
- On `ok: false`, inspect `error_code` and `usage_hint` to fix arguments directly.
