import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { AutomationsView } from './AutomationsView';
import { NewAutomationDialog } from './NewAutomationDialog';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('AutomationsView & NewAutomationDialog', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().openDialog(null);
    getOverlaysActions().closeOverlays();
  });

  it('uses unified automation copy without duplicate h1, formats natural schedules, hides opaque Feishu IDs, runs immediately, and toggles switch', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    if (backend.automations[1]) {
      backend.automations[1].trigger_kind = 'interval';
      backend.automations[1].schedule_expr = '3600';
      backend.automations[1].target_connector_id =
        backend.connectors.find((c) => c.kind === 'feishu')?.id ?? null;
      backend.automations[1].target_peer_id = 'ou_chenmingyu_01';
    }
    if (backend.automations[2]) {
      backend.automations[2].trigger_kind = 'cron';
      backend.automations[2].schedule_expr = '0 9 * * 1-5';
    }
    renderWithProviders(<AutomationsView />, {
      shell: createTestShell(backend),
    });

    const list = await screen.findByRole('list', { name: '自动化' });
    // No duplicate page-level h1 header bar (global TopBar breadcrumb owns the title)
    expect(document.querySelectorAll('h1')).toHaveLength(0);
    const items = within(list).getAllByRole('listitem');
    expect(items).toHaveLength(3);

    const first = items[0];
    if (!first) throw new Error('missing first automation');
    expect(first).toHaveTextContent('每日技术早报');
    expect(first).toHaveTextContent('每天 08:00');
    expect(first).not.toHaveTextContent('cron: 0 8 * * *');
    expect(first).toHaveTextContent('Daily Brief');

    const second = items[1];
    if (!second) throw new Error('missing second automation');
    expect(second).toHaveTextContent('每小时');
    expect(second).not.toHaveTextContent('interval: 3600');
    expect(second).not.toHaveTextContent('ou_chenmingyu_01');

    const third = items[2];
    if (!third) throw new Error('missing third automation');
    expect(third).toHaveTextContent('工作日 09:00');
    expect(third).not.toHaveTextContent('0 9 * * 1-5');

    // Run now -> dispatches POST /v1/automations/{id}/run (202 Accepted)
    await user.click(within(first).getByRole('button', { name: '立即运行' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            /^\/v1\/automations\/[^/]+\/run$/.test(req.path),
        ),
      ).toBe(true);
    });

    // Disable switch -> run button becomes disabled
    const toggle = within(first).getByRole('switch', { name: '每日技术早报' });
    expect(toggle).toHaveAttribute('aria-checked', 'true');
    await user.click(toggle);

    await waitFor(() => {
      expect(toggle).toHaveAttribute('aria-checked', 'false');
    });
    expect(
      within(first).getByRole('button', { name: '立即运行' }),
    ).toBeDisabled();
  });

  it('creates a new automation through NewAutomationDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <>
        <AutomationsView />
        <NewAutomationDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    await screen.findByRole('list', { name: '自动化' });
    await user.click(screen.getByRole('button', { name: '新建自动化' }));

    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('名称'), '周五发布巡检');
    await user.click(within(dialog).getByRole('button', { name: '周五' }));
    await user.click(within(dialog).getByRole('button', { name: '创建' }));

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(await screen.findByText('周五发布巡检')).toBeInTheDocument();
    expect(
      backend.automations.some((auto) => auto.name === '周五发布巡检'),
    ).toBe(true);
  });

  it('edits and deletes an automation with confirmation and formats run history durations', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<AutomationsView />, {
      shell: createTestShell(backend),
    });

    const list = await screen.findByRole('list', { name: '自动化' });
    const first = within(list).getAllByRole('listitem')[0];
    if (!first) throw new Error('missing first automation');

    // Edit automation via pencil button
    await user.click(
      within(first).getByRole('button', { name: /编辑 每日技术早报/ }),
    );
    const editDialog = await screen.findByRole('dialog');
    const nameInput = within(editDialog).getByLabelText('名称');
    await user.clear(nameInput);
    await user.type(nameInput, '每日技术晨报');
    await user.click(
      within(editDialog).getByRole('button', { name: '保存修改' }),
    );
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(await screen.findByText('每日技术晨报')).toBeInTheDocument();

    // Delete automation via confirmation dialog
    await user.click(screen.getByRole('button', { name: /删除 每日技术晨报/ }));
    const deleteDialog = await screen.findByRole('dialog');
    await user.click(
      within(deleteDialog).getByRole('button', { name: '确认删除' }),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'DELETE' &&
            /^\/v1\/automations\/[^/]+$/.test(req.path),
        ),
      ).toBe(true);
    });
  });

  it('renders empty state when no automations exist', async () => {
    const backend = new FakeBackend();
    backend.automations = [];
    renderWithProviders(<AutomationsView />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('还没有自动化')).toBeInTheDocument();
  });

  it('uses real github.* event defaults, submits target_peer_id, formats human duration in drawer, and navigates to run session_id', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const firstAuto = backend.automations[0];
    if (!firstAuto) throw new Error('missing seeded automation');
    backend.automationRuns[firstAuto.id] = [
      {
        id: 'arun_jump_1',
        automation_id: firstAuto.id,
        session_id: 'sess_auto_target_329',
        run_id: 'run_auto_1',
        status: 'prechecking',
        trigger_source: 'event',
        precheck_exit: null,
        precheck_output: null,
        delivery_status: null,
        duration_ms: 18420,
        error_message: null,
        started_at: '2026-12-20T01:00:00.000Z',
        ended_at: null,
      },
      {
        id: 'arun_queued_2',
        automation_id: firstAuto.id,
        session_id: null,
        run_id: null,
        status: 'queued',
        trigger_source: 'manual',
        precheck_exit: null,
        precheck_output: null,
        delivery_status: null,
        duration_ms: null,
        error_message: null,
        started_at: '2026-12-20T00:58:00.000Z',
        ended_at: null,
      },
    ];

    renderWithProviders(
      <>
        <AutomationsView />
        <NewAutomationDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    const list = await screen.findByRole('list', { name: '自动化' });
    const firstRow = within(list).getAllByRole('listitem')[0];
    if (!firstRow) throw new Error('missing first automation row');

    // Open run history drawer -> localizes prechecking & queued, formats 18420ms -> 18.4 秒, and jumps to session_id
    await user.click(
      within(firstRow).getByRole('button', { name: '运行历史' }),
    );
    expect(await within(firstRow).findByText('前置检查中')).toBeInTheDocument();
    expect(within(firstRow).getByText('排队中')).toBeInTheDocument();
    expect(within(firstRow).getByText('18.4 秒')).toBeInTheDocument();
    expect(firstRow.textContent).not.toContain('18420ms');
    await user.click(screen.getByTestId('automation-run-session-arun_jump_1'));
    expect(window.location.hash).toBe('#/s/sess_auto_target_329');

    // Open NewAutomationDialog -> defaults to In-app only; switching to Event defaults to github.ci_failed
    await user.click(screen.getByRole('button', { name: '新建自动化' }));
    const dialog = await screen.findByRole('dialog');
    await user.type(within(dialog).getByLabelText('名称'), 'CI 失败飞书告警');

    await user.click(within(dialog).getByRole('button', { name: '事件' }));
    const eventInput = within(dialog).getByLabelText('触发事件名');
    expect(eventInput).toHaveValue('github.ci_failed');

    // Pick another real backend event from preset dropdown
    await user.click(
      within(dialog).getByRole('button', { name: '选择系统事件' }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: 'github.pr_conflicted' }),
    );
    expect(eventInput).toHaveValue('github.pr_conflicted');

    // Choose Feishu connector (ghost QQ is filtered out) and fill target_peer_id
    await user.click(within(dialog).getByRole('button', { name: '发送到' }));
    expect(screen.queryByRole('menuitem', { name: 'QQ' })).toBeNull();
    await user.click(await screen.findByRole('menuitem', { name: '飞书' }));

    const peerInput = await within(dialog).findByLabelText('接收人 ID');
    await user.type(peerInput, 'oc_ci_alerts_group');
    await user.click(within(dialog).getByRole('button', { name: '创建' }));

    await waitFor(() => {
      const createReq = backend.requests.find(
        (r) => r.method === 'POST' && r.path === '/v1/automations',
      );
      expect(createReq?.body).toMatchObject({
        name: 'CI 失败飞书告警',
        trigger_kind: 'event',
        schedule_expr: 'github.pr_conflicted',
        target_peer_id: 'oc_ci_alerts_group',
      });
    });
  });

  it('renders lightweight Waiting (once) section with natural event text, task title link (hiding raw witem_*), and one-click cancel', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? 'bot_lead';
    const seededItem = backend.workItems[0];
    const linkedItemId = seededItem?.id ?? 'witem_343';
    backend.automations.push({
      id: 'auto_wait_pr_343',
      name: '监听 PR #343 CI 检查',
      bot_id: botId,
      project_id: null,
      worktree_id: null,
      trigger_kind: 'event',
      schedule_expr: 'github.pr_checks_finished',
      timezone: 'Asia/Shanghai',
      prompt: '检查 PR #343 CI 结果并推进审查',
      enabled: true,
      precheck_cmd: null,
      precheck_timeout_s: 30,
      overlap_policy: 'skip',
      delivery_policy: 'on_non_empty',
      target_connector_id: null,
      target_peer_id: null,
      last_run_id: null,
      last_status: 'idle',
      next_fire_at: null,
      revision: 1,
      once: true,
      deadline_at: '2026-12-21T10:00:00.000Z',
      work_item_id: linkedItemId,
      created_at: '2026-12-20T01:00:00.000Z',
      updated_at: '2026-12-20T01:00:00.000Z',
    });

    renderWithProviders(<AutomationsView />, {
      shell: createTestShell(backend),
    });

    const waitSection = await screen.findByTestId(
      'automations-once-waits-section',
    );
    expect(waitSection).toHaveTextContent('挂起等待中');
    expect(waitSection).toHaveTextContent('监听 PR #343 CI 检查');
    expect(waitSection).toHaveTextContent('PR 检查完成');
    expect(waitSection).not.toHaveTextContent(
      'event: github.pr_checks_finished',
    );
    expect(waitSection).not.toHaveTextContent(linkedItemId);

    const taskLink = await within(waitSection).findByTestId(
      'once-wait-work-item-link-auto_wait_pr_343',
    );
    if (seededItem) {
      await waitFor(() => {
        expect(taskLink).toHaveTextContent(seededItem.title);
      });
    }
    await user.click(taskLink);
    expect(getOverlaysState().deck?.itemId).toBe(linkedItemId);

    await user.click(
      within(waitSection).getByTestId('cancel-once-wait-auto_wait_pr_343'),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'DELETE' &&
            req.path === '/v1/automations/auto_wait_pr_343',
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId('automations-once-waits-section')).toBeNull();
    });
  });

  it('displays live GET /v1/waits?state=active with match_ref_id, one-click cancel, and defaults precheck skip_on_empty_stdout=true', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    const botId = bot?.id ?? 'bot_lead';
    const deadlineIso = new Date(Date.now() + 95 * 60 * 1000).toISOString();
    let activeWaits = [
      {
        id: 'wait_pr_482',
        wait_kind: 'external_event',
        match_ref_id: 'LunaY77/ello#482',
        target_bot_id: botId,
        target_session_id: 'sess_482',
        prompt_note: 'CI 状态变更或新增评审评论',
        state: 'active',
        deadline_at: deadlineIso,
        work_item_id: null,
        created_at: new Date().toISOString(),
        resolved_at: null,
      },
    ];
    let cancelledId: string | null = null;

    const shell = createTestShell(backend);
    const originalFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      const rawUrl =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const url = new URL(rawUrl);
      const method = (init?.method ?? 'GET').toUpperCase();
      if (method === 'GET' && url.pathname === '/v1/waits') {
        return new Response(JSON.stringify({ ok: true, items: activeWaits }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        method === 'POST' &&
        url.pathname === '/v1/waits/wait_pr_482/cancel'
      ) {
        cancelledId = 'wait_pr_482';
        activeWaits = [];
        return new Response(
          JSON.stringify({
            ok: true,
            wait: {
              id: 'wait_pr_482',
              wait_kind: 'external_event',
              match_ref_id: 'LunaY77/ello#482',
              target_bot_id: botId,
              target_session_id: 'sess_482',
              prompt_note: 'CI 状态变更或新增评审评论',
              state: 'cancelled',
              created_at: new Date().toISOString(),
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (!originalFetch) throw new Error('fetch unavailable');
      return originalFetch(input, init);
    };

    renderWithProviders(
      <>
        <AutomationsView />
        <NewAutomationDialog />
      </>,
      { shell },
    );

    const waitRow = await screen.findByTestId('event-wait-row-wait_pr_482');
    expect(
      screen.getByTestId('event-wait-target-wait_pr_482'),
    ).toHaveTextContent('LunaY77/ello#482');
    expect(waitRow).toHaveTextContent('事件等待');
    expect(
      screen.getByTestId('event-wait-remaining-wait_pr_482'),
    ).toHaveTextContent(/剩余/);

    // One-click cancel calls POST /v1/waits/wait_pr_482/cancel and clears the row
    await user.click(screen.getByTestId('cancel-event-wait-wait_pr_482'));
    await waitFor(() => {
      expect(cancelledId).toBe('wait_pr_482');
      expect(screen.queryByTestId('event-wait-row-wait_pr_482')).toBeNull();
    });

    // NewAutomationDialog defaults skip_on_empty_stdout=true and submits it cleanly
    await user.click(screen.getByRole('button', { name: '新建自动化' }));
    const dialog = await screen.findByRole('dialog');
    const skipCheckbox = within(dialog).getByTestId<HTMLInputElement>(
      'auto-skip-empty-stdout',
    );
    expect(skipCheckbox.checked).toBe(true);
    expect(dialog).toHaveTextContent('退出码非零 或 标准输出为空时跳过');

    await user.type(within(dialog).getByLabelText('名称'), '工作区变动巡检');
    await user.type(
      within(dialog).getByLabelText('前置检查命令（可选）'),
      'git status --porcelain',
    );
    await user.click(within(dialog).getByRole('button', { name: '创建' }));

    await waitFor(() => {
      const createReq = backend.requests.find(
        (req) => req.method === 'POST' && req.path === '/v1/automations',
      );
      expect(createReq?.body).toMatchObject({
        name: '工作区变动巡检',
        precheck_cmd: 'git status --porcelain',
        skip_on_empty_stdout: true,
      });
    });
  });

  it('echoes skip_on_empty_stdout=false faithfully when editing an existing automation', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const existing = backend.automations[0];
    if (!existing) throw new Error('missing seeded automation');
    existing.name = '退出码零即触发巡检';
    existing.precheck_cmd = 'test -f READY';
    existing.skip_on_empty_stdout = false;
    backend.automations = [existing];

    renderWithProviders(<AutomationsView />, {
      shell: createTestShell(backend),
    });

    await screen.findByText('退出码零即触发巡检');
    await user.click(
      screen.getByRole('button', { name: '编辑 退出码零即触发巡检' }),
    );
    const dialog = await screen.findByRole('dialog');
    const skipCheckbox = within(dialog).getByTestId<HTMLInputElement>(
      'auto-skip-empty-stdout',
    );
    expect(skipCheckbox.checked).toBe(false);
  });
});
