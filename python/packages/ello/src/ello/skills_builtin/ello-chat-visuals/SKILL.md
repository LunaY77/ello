---
name: ello-chat-visuals
description: Render interactive inline HTML visual cards (`::ello-visual{file="..." title="..."}`) inside chat bubbles using the session-isolated `ELLO_CHAT_SCRATCH_DIR`.
---

# Ello Inline Chat Visuals (`::ello-visual`)

When a chart, architecture comparison, metric summary, or compact interactive mockup communicates better than plain text, write a self-contained `.html` file inside `$ELLO_CHAT_SCRATCH_DIR` and embed it on its own line in your reply:

```text
::ello-visual{file="latency-compare.html" title="Latency Comparison"}
```

## Rules

1. Always write the file into the directory pointed to by environment variable `ELLO_CHAT_SCRATCH_DIR` (permissions `0700`, isolated per session).
2. Use a bare `.html` filename starting with a letter or digit (`[A-Za-z0-9][A-Za-z0-9._-]*\.html`); no subdirectories, no `..`, and keep total HTML size under 512 KB.
3. Put `::ello-visual{file="..." title="..."}` as its own standalone top-level Markdown paragraph with a blank line before and after it (never inside a code fence, inline backticks, blockquote, or list).
4. Use Ello semantic CSS variables (`var(--background)`, `var(--foreground)`, `var(--card)`, `var(--muted-foreground)`, `var(--border)`, `var(--primary)`, `var(--chart-1)`..`var(--chart-5)`) with optional inline fallbacks such as `var(--card, #ffffff)` so light and dark themes sync automatically. **Never redeclare `:root { --card: ...; --foreground: ...; }` in `<style>`** — redeclaring `:root` overrides the host-injected dark-mode tokens.
5. Never make network calls (`fetch`/`XMLHttpRequest` are blocked by `connect-src 'none'`). Inline local images (`<= 8 MiB` each, `<= 16 MiB` total) disable external CDN scripts automatically under dual-mode CSP.
