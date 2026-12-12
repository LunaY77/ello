import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { describe, expect, it, vi } from 'vitest';

import { buildSteps } from '../../model/steps';

import { HandoffReceiptCard } from './Blocks';
import { ResumeBanner } from './ResumeBanner';
import { resolveAuthRequiredFailure } from './transcript-state';

import { SessionHandoverDialog } from '@/features/sessions';
import type { Bot, RecordLine } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import { createDefaultBots, SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_BOTS: Bot[] = createDefaultBots('2026-12-02T08:00:00.000Z').slice(
  0,
  2,
);

describe('ResumeBanner & SessionHandoverDialog (UAT #4)', () => {
  it('renders interrupted banner with one-click Resume CTA', async () => {
    const onResume = vi.fn();
    const user = userEvent.setup();
    const { container } = renderWithProviders(
      <ResumeBanner kind="interrupted" onResume={onResume} />,
    );

    const banner = screen.getByTestId('resume-banner');
    expect(banner).toHaveTextContent('上次运行已中断');
    await user.click(within(banner).getByRole('button', { name: '继续运行' }));
    expect(onResume).toHaveBeenCalledWith(undefined);

    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations).toEqual([]);
  });

  it('renders MODEL_UNAVAILABLE banner with fallback model switcher and cross-harness handoff notice', async () => {
    const onResume = vi.fn();
    const user = userEvent.setup();
    renderWithProviders(
      <ResumeBanner
        kind="model_unavailable"
        unavailableModel="Gemini 4 Hydrogen"
        currentHarness="Antigravity"
        fallbackModels={[
          { model: 'Gemini 4 Flash', harness: 'Antigravity' },
          { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
        ]}
        onResume={onResume}
      />,
    );

    const select = screen.getByLabelText('备选模型');
    expect(screen.queryByText(/跨引擎交接待生效/)).toBeNull();

    await user.selectOptions(select, 'Claude Sonnet 5.5');
    expect(
      screen.getByText(/跨引擎交接待生效：Antigravity → Claude Code/),
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole('button', { name: '使用 Claude Sonnet 5.5 继续' }),
    );
    expect(onResume).toHaveBeenCalledWith({
      model: 'Claude Sonnet 5.5',
      harness: 'Claude Code',
    });
  });

  it('submits unified SessionHandoverDialog with target bot (no @ prefix), strategy, and optional note', async () => {
    const onConfirm = vi.fn().mockResolvedValue(undefined);
    const user = userEvent.setup();
    renderWithProviders(
      <SessionHandoverDialog
        open
        onOpenChange={vi.fn()}
        sessionTitle="排查认证链路"
        hasProject
        currentBotId={SEED_BOT_IDS.devLead}
        bots={SAMPLE_BOTS}
        onConfirm={onConfirm}
      />,
    );

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('移交当前会话')).toBeInTheDocument();
    expect(within(dialog).getByText(/原会话记录完整保留/)).toBeInTheDocument();
    // 严禁出现 @ 前缀，且当前 Bot 标记为“当前负责”
    expect(within(dialog).getByText('Dev Lead')).toBeInTheDocument();
    expect(within(dialog).queryByText('@Dev Lead')).toBeNull();
    expect(within(dialog).getByText('当前负责')).toBeInTheDocument();

    await user.click(within(dialog).getByText('最新状态摘要（推荐）'));
    await user.type(
      within(dialog).getByLabelText(/交接说明/),
      '请继续排查 SQLite 事务边界',
    );
    await user.click(within(dialog).getByTestId('handover-confirm-btn'));

    expect(onConfirm).toHaveBeenCalledWith({
      targetBotId: SAMPLE_BOTS[1]?.id,
      strategy: 'latest_status',
      note: '请继续排查 SQLite 事务边界',
    });
  });

  it('parses and renders persistent handoff.received and handoff.sent receipts from .v4.jsonl records', async () => {
    const records: RecordLine[] = [
      {
        seq: 1,
        node_id: 'nod_h1',
        kind: 'system.notice',
        data: {
          code: 'handoff.received',
          text: '## Handoff Pack (recent_turns)\n- Source bot: 全栈开发',
          metadata: {
            source_session_id: 'ses_src_1',
            source_session_title: '排查认证链路',
            source_bot_id: 'bot_src',
            source_bot_name: '全栈开发',
            strategy: 'recent_turns',
            note: '重点看凭据回退',
          },
        },
      },
      {
        seq: 2,
        node_id: 'nod_h2',
        kind: 'system.notice',
        data: {
          code: 'handoff.sent',
          text: 'Handed over to 代码审查员.',
          metadata: {
            target_session_id: 'ses_dst_1',
            target_session_title: '排查认证链路 → 代码审查员',
            target_bot_id: 'bot_dst',
            target_bot_name: '代码审查员',
            strategy: 'recent_turns',
          },
        },
      },
    ];

    const { steps } = buildSteps(records);
    expect(steps).toHaveLength(2);
    const [recvStep, sentStep] = steps;
    expect(recvStep?.kind).toBe('handoff.notice');
    expect(sentStep?.kind).toBe('handoff.notice');
    if (
      recvStep?.kind !== 'handoff.notice' ||
      sentStep?.kind !== 'handoff.notice'
    ) {
      throw new Error('Expected handoff.notice steps');
    }

    const user = userEvent.setup();
    renderWithProviders(
      <>
        <HandoffReceiptCard step={recvStep} />
        <HandoffReceiptCard step={sentStep} />
      </>,
    );

    const recvCard = screen.getByTestId('handoff-receipt-received');
    expect(recvCard).toHaveTextContent('承接自 全栈开发 的移交会话');
    expect(recvCard).toHaveTextContent('重点看凭据回退');
    await user.click(
      within(recvCard).getByRole('button', { name: '查看交接摘要' }),
    );
    expect(recvCard).toHaveTextContent('## Handoff Pack (recent_turns)');

    const sentCard = screen.getByTestId('handoff-receipt-sent');
    expect(sentCard).toHaveTextContent('已移交给 代码审查员 接力处理');
  });

  it('intercepts HARNESS_AUTH_REQUIRED with inline AgySignInCard and offers one-click retry after Google sign-in', async () => {
    const user = userEvent.setup();
    const onResume = vi.fn();
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: false,
      auth_mode: 'unknown',
      flow: null,
    };

    const { container } = renderWithProviders(
      <ResumeBanner
        kind="auth_required"
        reason="Antigravity 返回 -32000：未登录 Google 账号"
        currentHarness="Antigravity"
        onResume={onResume}
      />,
      { shell: createTestShell(backend) },
    );

    const banner = screen.getByTestId('resume-banner');
    expect(banner).toHaveAttribute('data-resume-kind', 'auth_required');
    expect(banner).toHaveTextContent('HARNESS_AUTH_REQUIRED');

    await user.click(screen.getByTestId('resume-auth-signin-btn'));
    const codeInput = await screen.findByTestId('agy-signin-code-input');
    await user.type(codeInput, '4/0AeanS0_banner_retry_ok');
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    const retryBtn = await screen.findByTestId('resume-auth-retry-btn');
    expect(retryBtn).toHaveTextContent('重试上一条消息');
    await user.click(retryBtn);
    expect(onResume).toHaveBeenCalledWith(undefined);

    const a11y = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11y.violations).toEqual([]);
  });

  it('does not re-trigger auth_required banner from historical runErrors after a newer run completes (P1-2)', () => {
    const staleErrors = [
      {
        runId: 'run_auth_fail_1',
        code: 'HARNESS_AUTH_REQUIRED',
        message: 'Antigravity -32000',
      },
    ];

    // Before persisted run.ended arrives, live stream error activates banner
    expect(resolveAuthRequiredFailure(null, staleErrors)).toEqual({
      runKey: 'run_auth_fail_1',
      reason: 'Antigravity -32000',
    });

    // Matching failed run.ended activates banner
    expect(
      resolveAuthRequiredFailure(
        {
          status: 'failed',
          runId: 'run_auth_fail_1',
          errorCode: 'HARNESS_AUTH_REQUIRED',
          errorMessage: 'Authentication required',
        },
        staleErrors,
      ),
    ).toEqual({
      runKey: 'run_auth_fail_1',
      reason: 'Authentication required',
    });

    // Once a subsequent run completes, historical HARNESS_AUTH_REQUIRED MUST NOT reopen banner
    expect(
      resolveAuthRequiredFailure(
        {
          status: 'completed',
          runId: 'run_success_2',
          errorCode: null,
          errorMessage: null,
        },
        staleErrors,
      ),
    ).toBeNull();

    // A newer run failing with a different error code also suppresses stale auth banner
    expect(
      resolveAuthRequiredFailure(
        {
          status: 'failed',
          runId: 'run_other_fail_3',
          errorCode: 'MODEL_UNAVAILABLE',
          errorMessage: 'Model offline',
        },
        staleErrors,
      ),
    ).toBeNull();
  });
});
