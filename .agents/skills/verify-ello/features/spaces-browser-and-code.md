# Spaces, Browser & Code — Cheatsheet & Gotchas

## Stable Selectors

| Target | Selector |
| :--- | :--- |
| Space tab bar & split | `[data-testid="bot-space-workspace"]` (`data-split="true"`), `[data-testid="space-tab-bar"]`, `[data-testid="space-tab-add-primary"]`, `[data-testid="space-tab-<tabId>"]`, `[data-testid="space-pane-primary" \| "space-pane-secondary"]`, `[data-testid="space-split-toggle"]`, `[data-testid="space-split-divider"]` |
| Built-in Browser (`WebContentsView`) | `[data-testid="browser-tab"]` (`data-browser-mode="desktop"`), `[data-browser-host="desktop"]` (`data-browser-tab-id`), `[data-testid="browser-toolbar"]`, `page.getByLabel(/^(页面地址\|Page URL)$/)`, `[data-testid="browser-loading-bar"]`, `[data-testid="browser-inspect-btn"]` |
| Code Explorer & Diff | `[data-testid="code-browser-panel"]`, `[data-testid="code-tree-drawer"]`, `button[aria-label="目录树" \| "Toggle file tree"]`, `span[data-git-status="M"]`, `.code-line[data-line="3"]`, `[data-testid="diff-view"]` |
| Terminal PTY | `[data-testid="terminal-surface"]` (`.xterm`), `[data-testid="terminal-microbar"]`, `button[aria-label="Ctrl+C"]` |

## Gotchas

- **Model priority**: Multi-step code-edit + browser-annotation journeys use `kimi-code-cn/k3.1-pro[1m]` (simple checks `kimi-code-cn/k3[1m]`, quota fallback `zai/glm-5.4[1m]`).
- **Silent `mock-zsh` without bound Git project**: Register `ctx.state.sampleRepoDir` first; otherwise `TerminalTab` falls back to `mock-zsh.ts` and `CodeBrowserPanel` renders `[data-testid="code-browser-unbound"]`.
- **Native `WebContentsView` screenshots**: `page.screenshot()` captures only the React frame; pair it with `ctx.saveBrowserTabScreenshot(browserTabId, slug)` (`window.elloDesktop.captureBrowserScreenshot(tabId)`) to prove embedded page rendering.
- **Closed Shadow DOM element annotation**: `inspect-script.ts` mounts inside `div[data-ello-inspect-host="1"]` with `mode: "closed"`. After clicking target element coordinates, rely on auto-focused `textarea` + `page.keyboard.type(...)` + `Enter`.
- **Clean up spawned dev servers**: Always stop background `python3 -m http.server` processes via `Ctrl+C` or `control-ello.mjs cleanup`.
