# Bot Skills, Tools & Identity — Cheatsheet & Gotchas

## Stable Selectors

| Target | Selector |
| :--- | :--- |
| Right inspector panel & tabs | `[data-testid="space-expand-right-panel"]`, `[data-testid="workspace-inspector-panel"]`, `[data-testid="inspector-tab-home" \| "inspector-tab-chats" \| "inspector-tab-memory" \| "inspector-tab-settings"]` |
| Single-name input (create / edit) | `NewBotDialog` single name input (`#nb-name` / `#nb-handle`), `input[id^="bot-settings-name-"]`, `[data-slot="bot-row"]`, `[data-testid="bot-home-header"]` |
| `SOUL.md` & `MEMORY.md` | `[data-testid="bot-memory-tab-soul"]`, `textarea[id^="soul-editor-"]`, `[data-testid="bot-memory-tab-topics"]`, `[data-testid="bot-memory-inspector"]`, `button[aria-label="删除" \| "Forget"]` |
| Built-in `ello-*` skill switches | `[data-testid="inspector-tab-settings"]` -> `button[role="switch"][aria-label="ello-browser" \| "ello-inbox" \| "ello-memory" \| "ello-swarm" \| "ello-items"]` |
| Tool switches | `[data-testid="inspector-tab-settings"]` -> `button[role="switch"][aria-label="联网搜索" \| "Web search" \| "内嵌浏览器" \| "Built-in browser" \| "终端命令" \| "Terminal"]` |
| Settings -> Engines & Agents | `#/settings/engines`, `#/settings/agents`, `[data-harness-icon="claude" \| "codex" \| "agy"]` |

## Gotchas

- **Model priority**: Simple identity/echo checks use `kimi-code-cn/k3[1m]` (`native`: `auto/kimi-k3`); multi-step skill checks use `kimi-code-cn/k3.1-pro[1m]` (`native`: `auto/kimi-k3.1-pro`); fallback `zai/glm-5.4[1m]` if Kimi quota is exhausted.
- **No UI-only pass**: Skill/tool switches must be verified with AI Echo Proof or real runtime interception (`SELECT json_extract(context_breakdown_json, '$.skills') FROM sessions WHERE id = '<sid>'`, on-disk `$ELLO_HOME/bots/<bot_id>/memory/*.md`, or blocked tool execution).
- **`AGY` `web` switch is intentionally disabled (`checked=true, disabled=true`)**: Antigravity executes server-side `search_web` outside ACP approval, so the UI honestly locks it on with a tooltip.
- **`agy` / `codex` system prompt refresh**: Both inject `<bot-context>` on initial session creation (`harness_ref` empty); open a fresh sub-session after modifying `SOUL.md`, `MEMORY.md`, or `allowed_skills`.
- **Single-name invariant**: Bots have a single unique `name` (supporting CJK & spaces, no `@` prefix in lists/headers/pickers); `MEMORY.md` UI is a topic card list, while raw Markdown editing applies only to `SOUL.md`.
