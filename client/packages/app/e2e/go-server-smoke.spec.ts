import { expect, test } from '@playwright/test';

import { connectToShell } from './connect-helper';
import {
  startGoServer,
  startMockOpenAIServer,
  trackBrowserErrors,
  type GoServerHandle,
} from './go-server-launcher';

interface HarnessListPayload {
  items: {
    harness_id: string;
    installed: boolean;
    healthy: boolean;
    models: { id: string }[];
  }[];
}

interface SkillListPayload {
  items: { name: string; slash_command: string; source: string }[];
  problems: unknown[];
}

interface ObservabilityStatusPayload {
  exporter: string;
  content_policy: string;
  langfuse_configured: boolean;
  export_health: {
    exported_spans: number;
    failed_exports: number;
    dropped_spans: number;
  };
}

interface RunScorePayload {
  score_id: string;
  recorded_locally: boolean;
}

interface BotCreatePayload {
  id: string;
  name: string;
}

interface SessionCreatePayload {
  id: string;
  title: string;
}

let activeServer: GoServerHandle | null = null;

test.afterEach(async () => {
  await activeServer?.stop();
  activeServer = null;
});

test('Go ello-server Smoke E2E: ConnectScreen auth, bootstrap, Global SSE, CORS, native harnesses, skills, and observability', async ({
  page,
}) => {
  activeServer = await startGoServer();
  const failures = trackBrowserErrors(page, activeServer.url);

  await connectToShell(page, activeServer.url, activeServer.token);
  await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
  await expect(page.getByTestId('chrome-topbar')).toBeVisible();
  await expect(page.getByTestId('all-bots-canvas')).toBeVisible();

  // Verify browser-origin authenticated CORS calls against Go ello-server.
  const apiProbe = await page.evaluate(
    async ({ baseUrl, bearer }) => {
      const headers = { Authorization: `Bearer ${bearer}` };
      const [hResp, sResp, oResp, scoreResp] = await Promise.all([
        fetch(`${baseUrl}/v1/harnesses`, { headers }),
        fetch(`${baseUrl}/v1/skills`, { headers }),
        fetch(`${baseUrl}/v1/observability/status`, { headers }),
        fetch(`${baseUrl}/v1/runs/run_pw_smoke_1/score`, {
          method: 'POST',
          headers: { ...headers, 'Content-Type': 'application/json' },
          body: JSON.stringify({ value: true, comment: 'playwright-go-smoke' }),
        }),
      ]);
      return {
        harnessesStatus: hResp.status,
        harnesses: (await hResp.json()) as HarnessListPayload,
        skillsStatus: sResp.status,
        skills: (await sResp.json()) as SkillListPayload,
        obsStatus: oResp.status,
        obs: (await oResp.json()) as ObservabilityStatusPayload,
        scoreStatus: scoreResp.status,
        score: (await scoreResp.json()) as RunScorePayload,
      };
    },
    { baseUrl: activeServer.url, bearer: activeServer.token },
  );

  expect(apiProbe.harnessesStatus).toBe(200);
  const nativeHarness = apiProbe.harnesses.items.find(
    (h) => h.harness_id === 'native',
  );
  expect(nativeHarness).toBeDefined();
  expect(nativeHarness?.installed).toBe(true);
  expect(nativeHarness?.healthy).toBe(true);
  expect(nativeHarness?.models.length).toBeGreaterThanOrEqual(4);

  expect(apiProbe.skillsStatus).toBe(200);
  expect(
    apiProbe.skills.items.some(
      (s) => s.slash_command === '/skill:go-e2e-skill',
    ),
  ).toBe(true);

  expect(apiProbe.obsStatus).toBe(200);
  expect(apiProbe.obs.exporter).toBe('none');
  expect(apiProbe.obs.langfuse_configured).toBe(false);
  expect(apiProbe.obs.export_health.exported_spans).toBe(0);

  expect(apiProbe.scoreStatus).toBe(200);
  expect(apiProbe.score.recorded_locally).toBe(true);
  expect(apiProbe.score.score_id).toMatch(/^score_/);

  expect(failures).toEqual([]);
});

test('Go ello-server Reload Replay E2E: Native dialogue + tool call replays after page.reload(), live Context bar updates, and zero pending badge remains', async ({
  page,
}) => {
  const mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (!ctx.hasToolOutput) {
      return {
        reasoning: 'Inspecting hello-replay.txt before replying',
        toolCalls: [
          {
            id: 'call_e2e_read_1',
            name: 'read',
            arguments: { file_path: 'hello-replay.txt' },
          },
        ],
        usage: {
          prompt_tokens: 1200,
          completion_tokens: 80,
          total_tokens: 1280,
        },
      };
    }
    const sawExpectedToken = ctx.toolOutputs.some((out) =>
      out.includes('ELLO_REPLAY_TOKEN_42'),
    );
    return {
      content: sawExpectedToken
        ? 'Verified workspace file: ELLO_REPLAY_TOKEN_42'
        : 'Tool output missing expected token',
      usage: { prompt_tokens: 1650, completion_tokens: 45, total_tokens: 1695 },
    };
  });

  try {
    activeServer = await startGoServer({
      extraEnv: {
        OPENAI_API_KEY: 'sk-local-go-e2e-mock',
        OPENAI_BASE_URL: mockOpenAI.url,
        ELLO_OPENAI_MODEL: 'gpt-5.2',
      },
      workspaceFiles: {
        'hello-replay.txt': 'ELLO_REPLAY_TOKEN_42\n',
      },
    });

    const projResp = await activeServer.apiJson('POST', '/v1/projects', {
      name: 'go-replay-workspace',
      root_path: activeServer.workDir,
    });
    expect(projResp.status).toBe(201);
    const createdProject = projResp.data as { id: string };

    const wtResp = await activeServer.apiJson(
      'GET',
      `/v1/projects/${createdProject.id}/worktrees`,
    );
    expect(wtResp.status).toBe(200);
    const primaryWorktreeId = (wtResp.data as { items?: { id: string }[] })
      .items?.[0]?.id;
    expect(primaryWorktreeId).toBeTruthy();

    const botResp = await activeServer.apiJson('POST', '/v1/bots', {
      name: 'Go Replay Bot',
      role: 'Records v4 replay verification',
      default_harness_id: 'native',
      default_model: 'openai',
      default_permission_mode: 'accept_edits',
      project_ids: [createdProject.id],
    });
    expect(botResp.status).toBe(201);
    const createdBot = botResp.data as BotCreatePayload;

    const sessResp = await activeServer.apiJson('POST', '/v1/sessions', {
      bot_id: createdBot.id,
      session_kind: 'project',
      project_id: createdProject.id,
      worktree_id: primaryWorktreeId,
      harness_id: 'native',
      title: 'Reload Replay Verification',
    });
    expect(sessResp.status).toBe(201);
    const createdSession = sessResp.data as SessionCreatePayload;

    const failures = trackBrowserErrors(page, activeServer.url);
    await connectToShell(page, activeServer.url, activeServer.token);
    await expect(page.getByTestId('all-bots-canvas')).toBeVisible();

    // Verify Bot overview route (/b/:botId) then navigate directly to the created session.
    const botsSection = page.getByTestId('chrome-bots-section');
    await expect(botsSection.getByText('Go Replay Bot').first()).toBeVisible();
    await botsSection.getByText('Go Replay Bot').first().click();
    await expect(page.getByTestId('bot-overview-page')).toBeVisible();
    await page.goto(`/#/s/${createdSession.id}`);
    const composer = page.getByRole('textbox', { name: '消息' });
    await expect(composer).toBeVisible();

    const userPrompt = 'Check hello-replay.txt and report the token';
    await composer.click();
    await page.keyboard.type(userPrompt);
    await page.keyboard.press('Enter');

    // 1. Live assertions (before reload):
    // - Assistant reply renders
    // - User prompt renders with ZERO "已送达，等待处理" pending badge residue
    // - Composer Context bar updates live to non-zero tokens without reload
    const log = page.getByRole('log', { name: '对话' });
    await expect(
      log.getByText('Verified workspace file: ELLO_REPLAY_TOKEN_42'),
    ).toBeVisible({ timeout: 25_000 });
    await expect(log.getByText(userPrompt)).toBeVisible();
    await expect(page.getByText('已送达，等待处理')).toHaveCount(0);

    const ctxTrigger = page.getByTestId('context-popover-trigger');
    await expect(ctxTrigger).toBeVisible();
    await expect(ctxTrigger).toHaveAttribute(
      'aria-label',
      /Context [1-9].* \/ (?:200\.0K|1M|[1-9]\d*(?:\.\d+)?[KM])/,
      { timeout: 15_000 },
    );

    // 2. Full page reload -> Records v4 replay must reconstruct user message,
    // reasoning/tool-call trace, and assistant reply with zero pending badge.
    await page.reload();
    await expect(page.getByRole('textbox', { name: '消息' })).toBeVisible({
      timeout: 20_000,
    });
    const reloadedLog = page.getByRole('log', { name: '对话' });
    await expect(reloadedLog.getByText(userPrompt)).toBeVisible();
    await expect(
      reloadedLog.getByText('Verified workspace file: ELLO_REPLAY_TOKEN_42'),
    ).toBeVisible();
    await expect(page.getByText('已送达，等待处理')).toHaveCount(0);

    const processTrace = page.getByTestId('process-trace').first();
    await expect(processTrace).toBeVisible();
    await processTrace.locator('button').first().click();
    await expect(
      page.getByText('Inspecting hello-replay.txt before replying'),
    ).toBeVisible();
    await expect(page.getByText('hello-replay.txt').first()).toBeVisible();

    expect(failures).toEqual([]);
  } finally {
    const srv = activeServer;
    activeServer = null;
    try {
      await srv?.stop();
    } finally {
      await mockOpenAI.stop();
    }
  }
});
