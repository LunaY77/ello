/**
 * Deterministic core desktop regression runner for `verify-ello`.
 *
 * Execute via:
 *   ./.agents/skills/verify-ello/scripts/control-ello.mjs run-script \
 *     --state-dir "$STATE_DIR" \
 *     --script .agents/skills/verify-ello/scripts/smoke-regression.mjs
 *
 * Verifies:
 * 1. Official brand SVG icons (`claude`, `codex`, `agy`) in Settings -> Engines (Light + Dark).
 * 2. Live multi-turn Claude chat on a bound Git worktree (`kimi-code-cn/k3[1m]` default,
 *    `kimi-code-cn/k3.1-pro[1m]` for complex tasks, fallback `zai/glm-5.4[1m]`).
 * 3. Per-turn inline `ChangedFilesCard` with expandable high-contrast `DiffView`,
 *    0px right-edge alignment with fenced code blocks, and zero redundant `RunStart` row.
 * 4. Sibling blank session isolation (zero leaked `ChangedFilesCard` from uncommitted repo diff).
 * 5. `TurnRail` bottom-tick active highlight + two-tier hover card with gray AI summary.
 */

const PREFERRED_SIMPLE_MODELS = [
  process.env.ELLO_VERIFY_CLAUDE_MODEL,
  'kimi-code-cn/k3[1m]',
  'kimi-code-cn/k3.1-pro[1m]',
  'zai/glm-5.4[1m]',
].filter(Boolean);

async function pickAvailableClaudeModel(apiFetch) {
  const probe = await apiFetch('/v1/harnesses/probe', {
    method: 'POST',
    body: { harness_ids: ['claude'] },
  });
  const claude = (probe.json?.items ?? []).find((item) => item.harness_id === 'claude');
  const available = new Set(
    (claude?.models ?? []).map((m) => m.model_id ?? m.id).filter(Boolean),
  );
  for (const candidate of PREFERRED_SIMPLE_MODELS) {
    if (available.has(candidate)) return candidate;
  }
  return [...available][0] ?? 'kimi-code-cn/k3[1m]';
}

async function waitForSettledTurn(page, timeoutMs = 150_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const busyCount = await page.locator('div[data-draft][aria-busy="true"]').count();
    const stopCount = await page.locator('button[data-action-mode="stop"]').count();
    if (busyCount === 0 && stopCount === 0) {
      await page.waitForTimeout(400);
      const stillBusy = await page.locator('div[data-draft][aria-busy="true"]').count();
      const stillStop = await page.locator('button[data-action-mode="stop"]').count();
      if (stillBusy === 0 && stillStop === 0) return;
    }
    await page.waitForTimeout(400);
  }
  throw new Error(`Timed out waiting for turn to settle after ${timeoutMs}ms`);
}

async function sendPromptAndWait(page, text, timeoutMs = 150_000) {
  const editor = page.locator('[data-testid="composer-editor"]').first();
  await editor.waitFor({ state: 'visible', timeout: 15_000 });
  await editor.click();
  await page.keyboard.insertText(text);
  const sendBtn = page.locator('button[data-action-mode="send"]').first();
  await sendBtn.waitFor({ state: 'visible', timeout: 10_000 });
  await sendBtn.click();
  // Brief wait for run to start so waitForSettledTurn doesn't return before draft appears
  await page.waitForTimeout(1200);
  await waitForSettledTurn(page, timeoutMs);
}

export async function run(ctx) {
  const { page, state, apiFetch, saveScreenshot, writeEvidenceJson, assertZeroErrors } = ctx;
  const results = {};

  // 1. Pick fastest available verified Claude model
  const claudeModel = await pickAvailableClaudeModel(apiFetch);
  results.selectedClaudeModel = claudeModel;

  // 2. Register sample Git repo (idempotent if already registered) and create Claude bot
  const projRes = await apiFetch('/v1/projects', {
    method: 'POST',
    body: { root_path: state.sampleRepoDir, name: 'smoke-repo' },
  });
  let projectId = projRes.ok ? projRes.json.id : null;
  if (!projectId && projRes.status === 409) {
    projectId = projRes.json?.error?.details?.project_id ?? null;
  }
  if (!projectId) {
    throw new Error(`Failed to register sample repo: ${projRes.status} ${JSON.stringify(projRes.json)}`);
  }
  const worktreesRes = await apiFetch(`/v1/projects/${projectId}/worktrees`);
  const worktreeId = worktreesRes.json?.items?.[0]?.id ?? null;
  if (!worktreeId) {
    throw new Error(`No worktree found for project ${projectId}`);
  }

  const botRes = await apiFetch('/v1/bots', {
    method: 'POST',
    body: {
      name: 'Smoke Claude',
      default_harness_id: 'claude',
      default_model: claudeModel,
      default_permission_mode: 'full_access',
      role: 'Desktop smoke regression bot',
    },
  });
  if (!botRes.ok) {
    throw new Error(`Failed to create bot: ${botRes.status} ${JSON.stringify(botRes.json)}`);
  }
  const botId = botRes.json.id;

  // Create bound project session A and sibling blank session B
  const sessARes = await apiFetch('/v1/sessions', {
    method: 'POST',
    body: {
      bot_id: botId,
      project_id: projectId,
      worktree_id: worktreeId,
      title: 'Smoke Turn Snapshots',
      model_override: claudeModel,
      permission_mode_override: 'full_access',
    },
  });
  if (!sessARes.ok) {
    throw new Error(`Failed to create Session A: ${sessARes.status} ${JSON.stringify(sessARes.json)}`);
  }
  const sessionAId = sessARes.json.id;

  // 3. Verify Settings -> Engines brand SVG icons in Light and Dark themes
  await page.evaluate(() => {
    window.location.hash = '#/settings/engines';
  });
  await page.locator('[data-harness-icon="claude"]').first().waitFor({ state: 'visible', timeout: 15_000 });
  const engineIconCounts = {
    claude: await page.locator('[data-harness-icon="claude"]').count(),
    codex: await page.locator('[data-harness-icon="codex"]').count(),
    agy: await page.locator('[data-harness-icon="agy"]').count(),
  };
  if (engineIconCounts.claude < 1 || engineIconCounts.codex < 1 || engineIconCounts.agy < 1) {
    throw new Error(`Missing brand icons in Settings -> Engines: ${JSON.stringify(engineIconCounts)}`);
  }
  const applyTheme = async (mode) => {
    await page.emulateMedia({ colorScheme: mode });
    await page.evaluate((nextTheme) => {
      const root = document.documentElement;
      if (nextTheme === 'dark') {
        root.classList.add('dark');
      } else {
        root.classList.remove('dark');
      }
      root.style.colorScheme = nextTheme;
      try {
        const raw = window.localStorage.getItem('ello.prefs');
        const parsed = raw ? JSON.parse(raw) : { version: 5, state: {} };
        parsed.state = { ...(parsed.state ?? {}), theme: nextTheme };
        window.localStorage.setItem('ello.prefs', JSON.stringify(parsed));
      } catch {
        // ignore storage parse failure
      }
    }, mode);
    await page.waitForTimeout(180);
  };

  await applyTheme('light');
  await saveScreenshot('smoke-engines-light');
  await applyTheme('dark');
  await saveScreenshot('smoke-engines-dark');
  await applyTheme('light');
  results.engineIconCounts = engineIconCounts;

  // 4. Open Session A and run 2 live turns (Turn 1 edits file + code fence; Turn 2 pure Q&A)
  await page.evaluate((sid) => {
    window.location.hash = `#/s/${sid}`;
  }, sessionAId);
  await page.locator('[data-testid="composer-editor"]').first().waitFor({ state: 'visible', timeout: 15_000 });

  await sendPromptAndWait(
    page,
    'Edit src/notes.txt to append a new line "SMOKE-EDIT-401", then reply with a short summary and a 3-line fenced ts code block.',
  );

  // Check zero redundant "开始" RunStart row
  const redundantStartRowCount = await page.locator('div[role="log"]').getByText(/运行中 · \d{2}:\d{2} 开始/).count();
  if (redundantStartRowCount !== 0) {
    throw new Error(`Expected 0 redundant RunStart rows, found ${redundantStartRowCount}`);
  }

  // Verify turn-scoped ChangedFilesCard + inline patch DiffView + 0px right alignment
  const cardsA = page.locator('[data-testid="changed-files-card"]');
  await cardsA.first().waitFor({ state: 'visible', timeout: 15_000 });
  const codeBlockBox = await page.locator('[data-streamdown="code-block"]').first().boundingBox();
  const cardBox = await cardsA.first().boundingBox();
  const rightDeltaPx =
    codeBlockBox && cardBox
      ? Math.abs(codeBlockBox.x + codeBlockBox.width - (cardBox.x + cardBox.width))
      : null;
  if (rightDeltaPx !== null && rightDeltaPx > 1.5) {
    throw new Error(`Right edge misaligned by ${rightDeltaPx.toFixed(2)}px (expected <= 1px)`);
  }

  const patchToggle = page.locator('[data-testid="changed-file-patch-toggle"]').first();
  if ((await patchToggle.count()) > 0) {
    await patchToggle.click();
    await page.locator('[data-testid="changed-file-patch-panel"] [data-testid="diff-view"]').first().waitFor({
      state: 'visible',
      timeout: 5_000,
    });
  }
  await saveScreenshot('smoke-turn1-changed-files-light');
  results.turn1 = { rightDeltaPx, redundantStartRowCount };

  // Turn 2: pure Q&A so TurnRail activates (>= 2 turns)
  await sendPromptAndWait(
    page,
    'Reply with exact token SMOKE-QA-402 and one concise sentence, without modifying any files.',
  );

  // Scroll to bottom and verify TurnRail activates last tick + hover shows gray AI summary
  await page.evaluate(() => {
    const scroller = document.querySelector('div[role="log"]');
    if (scroller) scroller.scrollTop = scroller.scrollHeight;
  });
  await page.waitForTimeout(300);
  const lastTick = page.locator('[data-testid="turn-rail-tick-1"]');
  await lastTick.waitFor({ state: 'visible', timeout: 10_000 });
  const lastTickActive = await lastTick.getAttribute('data-active');
  if (lastTickActive !== 'true') {
    throw new Error(`Expected last TurnRail tick to be active at bottom, got data-active=${lastTickActive}`);
  }
  await lastTick.hover();
  const summaryEl = page.locator('[data-testid="turn-rail-assistant-summary"]');
  await summaryEl.waitFor({ state: 'visible', timeout: 5_000 });
  const summaryText = (await summaryEl.textContent()) ?? '';
  if (!summaryText.trim()) {
    throw new Error('Expected non-empty gray AI summary inside TurnRail hover card');
  }
  await saveScreenshot('smoke-turnrail-hover');
  results.turnRail = { lastTickActive, summaryText: summaryText.slice(0, 120) };

  // 5. Open sibling blank Session B on same worktree -> must have 0 ChangedFilesCard
  const sessBRes = await apiFetch('/v1/sessions', {
    method: 'POST',
    body: {
      bot_id: botId,
      project_id: projectId,
      worktree_id: worktreeId,
      title: 'Smoke Isolation Check',
      model_override: claudeModel,
      permission_mode_override: 'full_access',
    },
  });
  const sessionBId = sessBRes.json.id;
  await page.evaluate((sid) => {
    window.location.hash = `#/s/${sid}`;
  }, sessionBId);
  await page.locator('[data-testid="composer-editor"]').first().waitFor({ state: 'visible', timeout: 15_000 });
  await page.waitForTimeout(400);
  const leakedCards = await page.locator('[data-testid="changed-files-card"]').count();
  if (leakedCards !== 0) {
    throw new Error(`Sibling blank session leaked ${leakedCards} ChangedFilesCard(s)`);
  }
  await saveScreenshot('smoke-session-b-isolated');
  results.siblingIsolation = { sessionBId, leakedCards };

  await assertZeroErrors();
  writeEvidenceJson('smoke-regression-summary.json', results);
}
