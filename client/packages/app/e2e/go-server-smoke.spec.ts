import { expect, test } from '@playwright/test';

import { connectToShell, openBotOverview } from './connect-helper';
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
  await expect(page.getByTestId('command-stage')).toBeVisible();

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
    await expect(page.getByTestId('command-stage')).toBeVisible();

    // Verify Bot profile route (/b/:botId via ⚙) then navigate directly to the created session.
    const botsSection = page.getByTestId('chrome-bots-section');
    await expect(botsSection.getByText('Go Replay Bot').first()).toBeVisible();
    await openBotOverview(page, 'Go Replay Bot');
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

    // Default noise level folds successful steps; switch to show_all to inspect full reasoning & tool trace
    await page.getByTestId('chrome-session-menu-trigger').click();
    await page.getByTestId('noise-level-option-show_all').click();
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

test('Go ello-server Flat RFC 9457 E2E: real problem+json & X-Trace-ID parsing, non-retryable AsyncState, and zero 502 forced sign-out on upstream auth error', async ({
  page,
}) => {
  const mockOpenAI = await startMockOpenAIServer(() => ({
    httpError: {
      status: 401,
      body: {
        error: {
          message: 'Incorrect API key provided by upstream provider',
          type: 'invalid_request_error',
          code: 'invalid_api_key',
        },
      },
    },
  }));

  try {
    activeServer = await startGoServer({
      extraEnv: {
        OPENAI_API_KEY: 'sk-local-invalid-upstream-key',
        OPENAI_BASE_URL: mockOpenAI.url,
        ELLO_OPENAI_MODEL: 'gpt-5.2',
      },
    });

    const botResp = await activeServer.apiJson('POST', '/v1/bots', {
      name: 'Upstream Auth Bot',
      role: 'Verifies flat RFC 9457 errors without 502 sign-out',
      default_harness_id: 'native',
      default_model: 'openai',
      default_permission_mode: 'accept_edits',
    });
    expect(botResp.status).toBe(201);
    const createdBot = botResp.data as BotCreatePayload;

    const sessResp = await activeServer.apiJson('POST', '/v1/sessions', {
      bot_id: createdBot.id,
      session_kind: 'project',
      harness_id: 'native',
      title: 'RFC 9457 Upstream Auth Verification',
    });
    expect(sessResp.status).toBe(201);
    const createdSession = sessResp.data as SessionCreatePayload;

    const failures = trackBrowserErrors(page, activeServer.url, {
      ignoreStatusPaths: [
        /^\/v1\/sessions\/sess_missing_rfc9457/,
        /^\/v1\/bots$/,
        /^\/v1\/bots\/bot_upstream_502_probe/,
      ],
    });
    await connectToShell(page, activeServer.url, activeServer.token);
    await expect(page.getByTestId('chrome-sidebar')).toBeVisible();

    // 1. Verify real Go ello-server emits flat RFC 9457 application/problem+json
    // and propagates W3C traceparent into X-Trace-ID / trace_id + X-Request-ID
    // on both 2xx and error responses (CORS-exposed to the browser).
    const testTraceId = '4bf92f3577b34da6a3ce929d0e0e4736';
    const testTraceparent = `00-${testTraceId}-00f067aa0ba902b7-01`;
    const rfcProbe = await page.evaluate(
      async ({ baseUrl, bearer, traceparent }) => {
        const headers = {
          Authorization: `Bearer ${bearer}`,
          traceparent,
        };
        const [okResp, notFoundResp, validationResp] = await Promise.all([
          fetch(`${baseUrl}/v1/health`, { headers }),
          fetch(`${baseUrl}/v1/sessions/sess_missing_rfc9457`, { headers }),
          fetch(`${baseUrl}/v1/bots`, {
            method: 'POST',
            headers: { ...headers, 'Content-Type': 'application/json' },
            body: JSON.stringify({
              name: 'Bad Bot',
              unknown_extra_field: true,
            }),
          }),
        ]);
        return {
          okStatus: okResp.status,
          okTraceHeader: okResp.headers.get('x-trace-id'),
          okRequestHeader: okResp.headers.get('x-request-id'),
          notFoundStatus: notFoundResp.status,
          notFoundContentType: notFoundResp.headers.get('content-type'),
          notFoundTraceHeader: notFoundResp.headers.get('x-trace-id'),
          notFoundRequestHeader: notFoundResp.headers.get('x-request-id'),
          notFoundBody: (await notFoundResp.json()) as Record<string, unknown>,
          validationStatus: validationResp.status,
          validationContentType: validationResp.headers.get('content-type'),
          validationBody: (await validationResp.json()) as Record<
            string,
            unknown
          >,
        };
      },
      {
        baseUrl: activeServer.url,
        bearer: activeServer.token,
        traceparent: testTraceparent,
      },
    );

    expect(rfcProbe.okStatus).toBe(200);
    expect(rfcProbe.okTraceHeader).toBe(testTraceId);
    expect(rfcProbe.okRequestHeader).toBeTruthy();

    expect(rfcProbe.notFoundStatus).toBe(404);
    expect(rfcProbe.notFoundContentType).toContain('application/problem+json');
    expect(rfcProbe.notFoundTraceHeader).toBe(testTraceId);
    expect(rfcProbe.notFoundRequestHeader).toBeTruthy();
    expect(rfcProbe.notFoundBody).toMatchObject({
      type: 'urn:ello:error:common.not_found',
      status: 404,
      code: 'common.not_found',
      origin: 'client',
      retryable: false,
      trace_id: testTraceId,
    });
    expect(rfcProbe.notFoundBody).not.toHaveProperty('error');
    expect(typeof rfcProbe.notFoundBody.request_id).toBe('string');

    expect(rfcProbe.validationStatus).toBe(422);
    expect(rfcProbe.validationContentType).toContain(
      'application/problem+json',
    );
    expect(rfcProbe.validationBody).toMatchObject({
      type: 'urn:ello:error:common.validation_error',
      status: 422,
      code: 'common.validation_error',
      origin: 'client',
      retryable: false,
      trace_id: testTraceId,
    });
    expect(rfcProbe.validationBody).not.toHaveProperty('error');

    // 2. Navigating to a missing session cleanly parses real flat 404
    // common.not_found and renders the missing-session state without retrying.
    await page.goto('/#/s/sess_missing_rfc9457');
    await expect(page.getByText('没有这个会话')).toBeVisible({
      timeout: 15_000,
    });
    await expect(page.getByRole('button', { name: '重试' })).toHaveCount(0);

    // 3. Direct HTTP 502 flat RFC 9457 upstream auth error (connector.auth_error,
    // origin='upstream', retryable=false) MUST NOT trigger 401 forced sign-out.
    await page.route(
      `${activeServer.url}/v1/bots/bot_upstream_502_probe*`,
      async (route) => {
        await route.fulfill({
          status: 502,
          headers: {
            'Content-Type': 'application/problem+json; charset=utf-8',
            'Access-Control-Allow-Origin': '*',
            'Access-Control-Expose-Headers':
              'X-Request-ID, X-Trace-ID, Retry-After',
            'X-Request-ID': 'req_e2e_502_probe',
            'X-Trace-ID': testTraceId,
          },
          body: JSON.stringify({
            type: 'urn:ello:error:connector.auth_error',
            title: 'Connector Auth Error',
            status: 502,
            detail: 'Upstream connector credentials rejected',
            code: 'connector.auth_error',
            origin: 'upstream',
            retryable: false,
            hint: 'Reconnect the upstream connector in settings.',
            request_id: 'req_e2e_502_probe',
            trace_id: testTraceId,
          }),
        });
      },
    );
    await page.goto('/#/b/bot_upstream_502_probe');
    await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
    await expect(page.getByTestId('connect-screen')).toHaveCount(0);
    await expect(page.getByTestId('revoked-unauthorized-card')).toHaveCount(0);
    await page.unroute(`${activeServer.url}/v1/bots/bot_upstream_502_probe*`);

    // 4. Real upstream 401 from MockOpenAI -> real ello-server translates to
    // harness.auth_required (502, origin='upstream') over SSE + persisted
    // run.ended JSONL without kicking the user back to ConnectScreen.
    await page.goto(`/#/s/${createdSession.id}`);
    const composer = page.getByRole('textbox', { name: '消息' });
    await expect(composer).toBeVisible({ timeout: 15_000 });
    await composer.click();
    await page.keyboard.type('Trigger upstream auth failure');
    await page.keyboard.press('Enter');

    await expect(
      page
        .getByTestId('resume-banner')
        .or(page.getByTestId('run-error-card'))
        .first(),
    ).toBeVisible({ timeout: 25_000 });

    // Confirm user remains authenticated inside the shell (zero 502 sign-out).
    await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
    await expect(page.getByTestId('connect-screen')).toHaveCount(0);
    await expect(page.getByTestId('revoked-unauthorized-card')).toHaveCount(0);

    // Confirm control-plane session auth is still intact after the upstream failure.
    const postHealth = await activeServer.apiJson('GET', '/v1/health');
    expect(postHealth.status).toBe(200);
    const unexpectedFailures = failures.filter(
      (msg) =>
        !/^console\.error: Failed to load resource: the server responded with a status of (404|422|502)\b/.test(
          msg,
        ),
    );
    expect(unexpectedFailures).toEqual([]);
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
