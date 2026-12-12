# Ello Verification Quick-Reference Index

Concise selector cheatsheets and runtime gotchas for driving Ello via `control-ello.mjs`.

## Baseline Rules

- Keep `STATE_DIR` and `EVIDENCE_DIR` separate, outside `~/.ello` and the repo root (prefer `$HOME/.cache/ello-verify/` so `sample-repo` passes `/v1/projects` browse-root checks).
- Run `launch` -> `doctor` (must exit `0`) before any `run-script`, and always run `cleanup` afterwards.
- **Model selection**: Claude simple/echo -> `kimi-code-cn/k3[1m]`, complex/multi-step -> `kimi-code-cn/k3.1-pro[1m]`, quota fallback -> `zai/glm-5.4[1m]`; Native -> `auto/kimi-k3` / `auto/kimi-k3.1-pro`.
- End every `run(ctx)` script with `await ctx.assertZeroErrors()`.
- Run [../scripts/smoke-regression.mjs](../scripts/smoke-regression.mjs) for fast core desktop regression.

## Feature Cheatsheets

- [Chat & multimodal](./chat-and-multimodal.md) — engines, image/web-annotation AI Echo Proof, per-turn `ChangedFilesCard`, `TurnRail`, `DiffView`, error cards.
- [Bot skills, tools & identity](./bot-skills-tools-and-identity.md) — single-name identity, `SOUL.md` / `MEMORY.md`, built-in `ello-*` skills, tool switches.
- [Multi-bot mail, items & handover](./multi-bot-mail-items-and-handover.md) — cross-engine `ello mail`, work items & Mission Control, session handover.
- [Spaces, browser & code](./spaces-browser-and-code.md) — Bot Spaces tabs/splits, `WebContentsView` + annotations, Code Explorer, PTY terminal.
