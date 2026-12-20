import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { SoulEditProposalData } from '../model/soul-edit';

import { SoulEditProposalCard } from './SoulEditProposalCard';

import { ApiError } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_PROPOSAL: SoulEditProposalData = {
  inboxItemId: 'inb_soul_edit_1',
  botId: 'bot_coder',
  botName: '@coder',
  baseSha256: 'base123',
  proposedSha256: 'prop456',
  proposedContent: '# coder\n\nAlways run tests before opening PR.\n',
  unifiedDiff: [
    '@@ -1,3 +1,4 @@',
    ' # coder',
    '-Skip local lint checks.',
    '+Always run tests before opening PR.',
    '+Never add Co-Authored-By trailers.',
    ' Reply concisely in Chinese.',
  ].join('\n'),
  addedLines: 2,
  removedLines: 1,
  reason: '固化提 PR 前本地门禁与提交信息纪律',
  status: 'pending',
};

describe('SoulEditProposalCard', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders .security-surface neutral card with pure bot name, diff stats, reason, and collapses in-place on approve', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.inbox.push({
      id: SAMPLE_PROPOSAL.inboxItemId,
      kind: 'soul_edit' as never,
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'Update SOUL.md',
      summary: SAMPLE_PROPOSAL.reason ?? '',
      payload: {
        bot_id: 'bot_coder',
        bot_name: 'coder',
        proposed_content: SAMPLE_PROPOSAL.proposedContent,
        unified_diff: SAMPLE_PROPOSAL.unifiedDiff,
      },
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });

    renderWithProviders(
      <SoulEditProposalCard proposal={SAMPLE_PROPOSAL} sessionId="ses_1" />,
      { shell: createTestShell(backend) },
    );

    const card = screen.getByTestId('soul-edit-proposal-card');
    expect(card).toHaveClass('security-surface');
    expect(screen.getByTestId('soul-proposal-warning-dot')).toHaveClass(
      'bg-warning-dot',
    );
    expect(screen.getByTestId('soul-proposal-bot-chip')).toHaveTextContent(
      /^coder$/,
    );
    expect(screen.getByTestId('soul-proposal-diff-stats')).toHaveTextContent(
      '+2',
    );
    expect(screen.getByTestId('soul-proposal-diff-stats')).toHaveTextContent(
      '-1',
    );
    expect(screen.getByTestId('soul-proposal-reason')).toHaveTextContent(
      '固化提 PR 前本地门禁与提交信息纪律',
    );

    const approveBtn = screen.getByTestId('soul-proposal-approve-btn');
    await waitFor(() => {
      expect(approveBtn).toBeEnabled();
    });
    await user.click(approveBtn);

    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === '/v1/inbox/inb_soul_edit_1/resolve' &&
            (req.body as { decision?: string } | null)?.decision === 'allow',
        ),
      ).toBe(true);
    });

    const resolved = await screen.findByTestId('soul-edit-proposal-resolved');
    expect(resolved).toHaveTextContent('已批准更新 coder 的 SOUL.md (+2 -1)');

    // Clicking the 34px collapsed row re-expands read-only historical diff
    await user.click(screen.getByTestId('soul-edit-resolved-toggle'));
    expect(screen.getByTestId('soul-diff-viewport')).toHaveTextContent(
      'Always run tests before opening PR.',
    );
  });

  it('surfaces inline 409 conflict notice with refresh action and supports deny flow', async () => {
    const user = userEvent.setup();
    const onRefresh = vi.fn();
    const onDecision = vi
      .fn<(decision: 'allow' | 'deny') => Promise<void>>()
      .mockRejectedValueOnce(new ApiError(409, 'CONFLICT', 'sha mismatch'))
      .mockResolvedValueOnce(undefined);

    renderWithProviders(
      <SoulEditProposalCard
        proposal={SAMPLE_PROPOSAL}
        onDecision={onDecision}
        onRefresh={onRefresh}
      />,
    );

    const approveBtn = screen.getByTestId('soul-proposal-approve-btn');
    await waitFor(() => {
      expect(approveBtn).toBeEnabled();
    });
    await user.click(approveBtn);
    expect(
      await screen.findByTestId('soul-proposal-conflict'),
    ).toHaveTextContent('SOUL.md 已被其他修改更新');

    await user.click(screen.getByTestId('soul-proposal-refresh-btn'));
    expect(onRefresh).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('soul-proposal-deny-btn'));
    expect(
      await screen.findByTestId('soul-edit-proposal-resolved'),
    ).toHaveTextContent('已拒绝更新 coder 的 SOUL.md');
  });
});
