# Ello desktop verification map

This directory is the maintained verification specification for user-facing behavior in the Ello desktop application (`ello serve` plus Electron 40). Read this index first, run `launch` and `doctor` from [SKILL.md](../SKILL.md), and execute the matching feature guide.

## Baseline preconditions

- Start an isolated instance with `./.agents/skills/verify-ello/scripts/control-ello.mjs launch --state-dir "$STATE_DIR" --evidence-dir "$EVIDENCE_DIR"`.
- Keep `STATE_DIR` and `EVIDENCE_DIR` separate and outside `~/.ello` and the repository root (for example under `$HOME/.cache/ello-verify/`, which keeps `sample-repo` directly inside `$STATE_DIR/sample-repo`).
- Run `./.agents/skills/verify-ello/scripts/control-ello.mjs doctor --state-dir "$STATE_DIR"` and require exit code `0` (`health_200`, `sqlite_migrations`, `electron_renderer_and_zero_errors`, `engines_auth_ready`, and `host_home_ello_untouched`).
- Use model `zai/glm-5.4[1m]` (displayed as **GLM-5.4 · Z.ai** or **glm-5.4 (zai)**) for every live Claude Code run.
- Never drive an Electron window or `ello serve` port that was not created by the current `$STATE_DIR/state.json`.

## Driving conventions

- Start each recipe from a clean `launch` state unless its `Preconditions:` block requires prior state.
- Drive the Electron 40 window through `./.agents/skills/verify-ello/scripts/control-ello.mjs run-script --state-dir "$STATE_DIR" --script <journey.mjs>`.
- Prefer `data-testid`, ARIA roles, and accessible names over positional selectors. Ello defaults to `zh-CN` (`简体中文`) and supports switching to `en` (`English`) from `[data-testid="rail-account"]`.
- Register `state.sampleRepoDir` through `[data-testid="composer-add-project"]`, open a `draft` sub-session via `[data-testid="space-tab-add-primary"]` -> `[data-testid="space-add-draft-primary"]`, and click `[data-testid="composer-worktree-trigger"]` -> `button[data-worktree-id]` before sending the first message so `POST /v1/sessions` binds `worktree_id`. `ello serve` restricts `/v1/projects` paths to `$HOME` and `/Volumes`, so `/tmp` repositories return HTTP `403`.
- Run `ctx.assertZeroErrors()` at the end of every scripted journey so renderer `console.error`, `pageerror`, and main-process crashes fail the run immediately.
- Run `./.agents/skills/verify-ello/scripts/control-ello.mjs cleanup --state-dir "$STATE_DIR"` after every run, including failed runs.

## Proof and skip reporting

- Apply the **AI Echo Proof** rule to every journey where context, attachments, annotations, identity files, skills, tools, mail, work items, or handover packs cross into an engine. Never treat HTTP `200` or a rendered toggle as passing proof.
- Every passing proof requires three saved artifacts under `$EVIDENCE_DIR`:
	1. Assistant text in `div[role="log"]` repeating the exact run-unique nonce token or real CLI output.
	2. Deterministic PNG screenshots (`animations: "disabled"`) under `$EVIDENCE_DIR/screenshots/`, paired with a native `WebContentsView` screenshot (`saveBrowserTabScreenshot`) whenever `BrowserTab` is open.
	3. On-disk SQLite and `SessionJournal` dumps from `control-ello.mjs inspect --state-dir "$STATE_DIR" --session <sess_id> --out <file.json>`.
- Record the sub-feature ID and entry point with every saved artifact.
- If an entry point or runtime check fails because a base capability is unwired or missing, report the failure honestly with the attempted command and observed state. Never weaken a journey to make a stub pass.

## Feature entry contract

Each feature file begins with an H1 title and one summary paragraph, followed by four H2 sections in this exact order:

1. `Sub-features` lists short stable IDs with one sentence per behavior.
2. `How to get to it (user POV)` lists every user-facing entry point in the Electron app or CLI.
3. `Driving it with control-ello` starts with `Preconditions:` and pairs each user action with exact selectors, commands, and observable proof.
4. `Gotchas` lists runtime traps and known base gaps that invalidate naive checks.

## Features

- [Chat and multimodal](./chat-and-multimodal.md) covers multi-engine chat (`claude` `zai/glm-5.4[1m]`, `agy`, `native`), image and web-annotation AI Echo Proof, streaming tool traces, reload-persistent run error cards, and isolated per-turn modified file snapshots.
- [Bot skills, tools, and identity](./bot-skills-tools-and-identity.md) covers single-name Bot identity across UI and prompt context, `SOUL.md` and `MEMORY.md` runtime injection, and real runtime enforcement of built-in `ello-*` skills and tool switches.
- [Multi-bot mail, items, and handover](./multi-bot-mail-items-and-handover.md) covers cross-engine `ello mail send` and `ello mail reply` (including `agy`), work items creation and status transitions, and linked or in-place session handover.
- [Spaces, browser, and code](./spaces-browser-and-code.md) covers Bot Spaces tabs and split panes, built-in Electron `WebContentsView` browsing and element annotation, Code Explorer file trees and line diffs, and backend PTY terminals with port detection.
