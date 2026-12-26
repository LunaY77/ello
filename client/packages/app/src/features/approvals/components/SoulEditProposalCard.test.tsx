import { useQueryClient } from '@tanstack/react-query';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { SoulEditProposalData } from '../model/soul-edit';

import { SoulEditProposalCard } from './SoulEditProposalCard';

import { queryKeys, useInbox } from '@/features/connection';
import { ApiError, type InboxItem } from '@/lib/api';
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
      kind: 'soul_edit',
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
        backend.requests.some((req) => {
          const body = req.body as { kind?: string; decision?: string } | null;
          return (
            req.method === 'POST' &&
            req.path === '/v1/inbox/inb_soul_edit_1/resolve' &&
            body?.kind === 'soul_edit' &&
            body.decision === 'allow'
          );
        }),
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
    ).toHaveTextContent(
      'SOUL.md 变更提议已过期、被取消或版本已变化，请刷新后查看最新状态',
    );

    await user.click(screen.getByTestId('soul-proposal-refresh-btn'));
    expect(onRefresh).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('soul-proposal-deny-btn'));
    expect(
      await screen.findByTestId('soul-edit-proposal-resolved'),
    ).toHaveTextContent('已拒绝更新 coder 的 SOUL.md');
  });

  it('hydrates unified_diff from InboxItem when system.notice metadata omits unified_diff (pending & resolved history)', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.inbox.push({
      id: 'inb_soul_hydrate_1',
      kind: 'soul_edit',
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'Update SOUL.md',
      summary: '固化本地门禁纪律',
      payload: {
        inbox_item_id: 'inb_soul_hydrate_1',
        bot_id: 'bot_coder',
        bot_name: 'coder',
        base_sha256: 'base_aaa',
        proposed_sha256: 'prop_bbb',
        old_content: '# coder\n- Skip local checks.\n',
        proposed_content: '# coder\n+Always run full checks.\n',
        unified_diff: [
          '@@ -1,2 +1,2 @@',
          ' # coder',
          '-Skip local checks.',
          '+Always run full checks.',
        ].join('\n'),
        added_lines: 1,
        removed_lines: 1,
        reason: '固化本地门禁纪律',
      },
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });

    // Real Go backend system.notice(code="bot.soul_proposal") omits unified_diff
    const noticeOnlyProposal: SoulEditProposalData = {
      inboxItemId: 'inb_soul_hydrate_1',
      botId: 'bot_coder',
      botName: 'coder',
      baseSha256: 'base_aaa',
      proposedSha256: 'prop_bbb',
      unifiedDiff: '',
      addedLines: 1,
      removedLines: 1,
      reason: '固化本地门禁纪律',
      status: 'pending',
    };

    renderWithProviders(
      <SoulEditProposalCard proposal={noticeOnlyProposal} sessionId="ses_1" />,
      { shell: createTestShell(backend) },
    );

    // Hydrated from GET /v1/inbox/inb_soul_hydrate_1 instead of rendering "暂无差异内容"
    const viewport = await screen.findByTestId('soul-diff-viewport');
    expect(viewport).toHaveTextContent('Always run full checks.');
    expect(screen.queryByText('暂无差异内容')).not.toBeInTheDocument();

    // Approve -> collapses to 34px row with kind="soul_edit" verified
    await user.click(screen.getByTestId('soul-proposal-approve-btn'));
    expect(
      await screen.findByTestId('soul-edit-proposal-resolved'),
    ).toHaveTextContent('已批准更新 coder 的 SOUL.md (+1 -1)');

    // Expanding collapsed historical row still displays hydrated diff
    await user.click(screen.getByTestId('soul-edit-resolved-toggle'));
    expect(screen.getByTestId('soul-diff-viewport')).toHaveTextContent(
      'Always run full checks.',
    );

    // Verify fake-backend strictly rejects soul_edit resolve missing kind with HTTP 422
    backend.inbox.push({
      id: 'inb_soul_422_check',
      kind: 'soul_edit',
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'Update SOUL.md',
      summary: '',
      payload: { bot_id: 'bot_coder', unified_diff: '' },
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    const res422 = await backend.handle({
      method: 'POST',
      path: '/v1/inbox/inb_soul_422_check/resolve',
      query: new URLSearchParams(),
      body: { decision: 'allow' },
      authorization: `Bearer ${backend.token}`,
    });
    expect(res422.status).toBe(422);
  });

  it('safely hydrates diff from real useInbox InfiniteData ({ pages }) and direct inboxItem cache without crashing', async () => {
    const backend = new FakeBackend();
    const infiniteItem: InboxItem = {
      id: 'inb_soul_inf_1',
      kind: 'soul_edit',
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'Update SOUL.md',
      summary: '来自 InfiniteData 缓存',
      payload: {
        inbox_item_id: 'inb_soul_inf_1',
        bot_id: 'bot_coder',
        bot_name: 'coder',
        unified_diff: [
          '@@ -1,1 +1,2 @@',
          ' # coder',
          '+Hydrated from InfiniteData pages cache.',
        ].join('\n'),
        added_lines: 1,
        removed_lines: 0,
      },
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox.push(infiniteItem);

    const directItem: InboxItem = {
      ...infiniteItem,
      id: 'inb_soul_direct_1',
      payload: {
        inbox_item_id: 'inb_soul_direct_1',
        bot_id: 'bot_coder',
        bot_name: 'coder',
        unified_diff: [
          '@@ -1,1 +1,2 @@',
          ' # coder',
          '+Hydrated from direct inboxItem cache.',
        ].join('\n'),
        added_lines: 1,
        removed_lines: 0,
      },
    };

    function MixedCacheHarness() {
      const queryClient = useQueryClient();
      const inboxQuery = useInbox({ state: 'pending', limit: 100 });
      const [seeded, setSeeded] = useState(false);

      useEffect(() => {
        // Seed both a null ['inbox', 'item', ...] entry and a populated single-item cache entry
        queryClient.setQueryData(queryKeys.inboxItem('inb_other_null'), null);
        queryClient.setQueryData(
          queryKeys.inboxItem('inb_soul_direct_1'),
          directItem,
        );
        setSeeded(true);
      }, [queryClient]);

      if (!seeded || inboxQuery.items.length === 0) return null;

      return (
        <>
          <div data-testid="card-from-infinite">
            <SoulEditProposalCard
              proposal={{
                inboxItemId: 'inb_soul_inf_1',
                botId: 'bot_coder',
                botName: 'coder',
                baseSha256: 'b1',
                proposedSha256: 'p1',
                unifiedDiff: '',
                addedLines: 1,
                removedLines: 0,
                reason: null,
                status: 'pending',
              }}
            />
          </div>
          <div data-testid="card-from-direct">
            <SoulEditProposalCard
              proposal={{
                inboxItemId: 'inb_soul_direct_1',
                botId: 'bot_coder',
                botName: 'coder',
                baseSha256: 'b2',
                proposedSha256: 'p2',
                unifiedDiff: '',
                addedLines: 1,
                removedLines: 0,
                reason: null,
                status: 'pending',
              }}
            />
          </div>
        </>
      );
    }

    renderWithProviders(<MixedCacheHarness />, {
      shell: createTestShell(backend),
    });

    const infiniteHost = await screen.findByTestId('card-from-infinite');
    expect(infiniteHost).toHaveTextContent(
      'Hydrated from InfiniteData pages cache.',
    );

    const directHost = screen.getByTestId('card-from-direct');
    expect(directHost).toHaveTextContent(
      'Hydrated from direct inboxItem cache.',
    );
  });

  it('sends expected_revision and expected_args_hash and transitions to read-only cancelled state when inbox item cancels', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.inbox.push({
      id: 'inb_soul_cas_1',
      kind: 'soul_edit',
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'Update SOUL.md',
      summary: 'CAS verification',
      args_hash: 'hash_soul_cas_1',
      payload: {
        bot_id: 'bot_coder',
        bot_name: 'coder',
        proposed_content: '# coder\n\nUpdated.\n',
        unified_diff: '@@ -1 +1 @@\n-Old\n+Updated.',
      },
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 3,
    });

    const { unmount } = renderWithProviders(
      <SoulEditProposalCard
        proposal={{
          ...SAMPLE_PROPOSAL,
          inboxItemId: 'inb_soul_cas_1',
        }}
        sessionId="ses_1"
      />,
      { shell: createTestShell(backend) },
    );

    await waitFor(() => {
      expect(screen.getByTestId('soul-proposal-approve-btn')).toBeEnabled();
    });
    await user.click(screen.getByTestId('soul-proposal-approve-btn'));

    await waitFor(() => {
      const resolveReq = backend.requests.find(
        (r) =>
          r.method === 'POST' && r.path === '/v1/inbox/inb_soul_cas_1/resolve',
      );
      expect(resolveReq).toBeDefined();
      const body = resolveReq?.body as {
        expected_revision?: number;
        expected_args_hash?: string;
      };
      expect(body.expected_revision).toBe(3);
      expect(body.expected_args_hash).toBe('hash_soul_cas_1');
    });
    unmount();

    // Cancelled soul proposal renders read-only without Approve/Deny buttons
    renderWithProviders(
      <SoulEditProposalCard
        proposal={{
          ...SAMPLE_PROPOSAL,
          inboxItemId: 'inb_soul_cancelled_1',
          status: 'cancelled',
        }}
      />,
    );
    const resolvedBar = screen.getByTestId('soul-edit-proposal-resolved');
    expect(resolvedBar).toHaveAttribute('data-proposal-status', 'cancelled');
    expect(screen.queryByTestId('soul-proposal-approve-btn')).toBeNull();
    expect(screen.queryByTestId('soul-proposal-deny-btn')).toBeNull();
  });

  it('cancels in-flight initial inbox GET on 409 conflict and hydrates authoritative cancelled state without sticking in pending', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.inbox.push({
      id: 'inb_soul_race_409',
      kind: 'soul_edit',
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'Update SOUL.md',
      summary: 'Race check',
      payload: {
        bot_id: 'bot_coder',
        bot_name: 'coder',
        proposed_content: '# coder\n\nRace update.\n',
        unified_diff: '@@ -1 +1 @@\n-Old\n+Race update.',
      },
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });

    const baseShell = createTestShell(backend);
    const baseFetch = baseShell.shellOptions.fetch;
    let getCount = 0;
    const firstGetHolder: { release?: () => void } = {};
    const raceShell = {
      ...baseShell,
      shellOptions: {
        ...baseShell.shellOptions,
        fetch: async (input: RequestInfo | URL, init?: RequestInit) => {
          const url =
            typeof input === 'string'
              ? input
              : input instanceof URL
                ? input.toString()
                : input.url;
          const method = init?.method ?? 'GET';
          if (
            method === 'GET' &&
            url.endsWith('/v1/inbox/inb_soul_race_409') &&
            getCount === 0
          ) {
            getCount += 1;
            // Hold the first GET in-flight (state.data === undefined) while the user clicks approve
            await new Promise<void>((resolve) => {
              firstGetHolder.release = resolve;
              init?.signal?.addEventListener('abort', () => {
                resolve();
              });
            });
            if (init?.signal?.aborted) {
              throw new DOMException('Aborted', 'AbortError');
            }
          }
          if (
            method === 'POST' &&
            url.includes('/v1/inbox/inb_soul_race_409/resolve')
          ) {
            const row = backend.inbox.find((i) => i.id === 'inb_soul_race_409');
            if (row) {
              row.state = 'cancelled';
              row.revision = 2;
            }
            return new Response(
              JSON.stringify({
                type: 'urn:ello:error:collab.already_resolved',
                title: 'Already Resolved',
                status: 409,
                code: 'collab.already_resolved',
                detail: 'Proposal was cancelled',
                origin: 'client',
                retryable: false,
              }),
              {
                status: 409,
                headers: {
                  'Content-Type': 'application/problem+json; charset=utf-8',
                },
              },
            );
          }
          if (!baseFetch) throw new Error('missing baseFetch');
          return await baseFetch(input, init);
        },
      },
    };

    renderWithProviders(
      <SoulEditProposalCard
        proposal={{
          ...SAMPLE_PROPOSAL,
          inboxItemId: 'inb_soul_race_409',
        }}
        sessionId="ses_1"
      />,
      { shell: raceShell },
    );

    const approveBtn = await screen.findByTestId('soul-proposal-approve-btn');
    await user.click(approveBtn);

    await waitFor(() => {
      const resolvedBar = screen.getByTestId('soul-edit-proposal-resolved');
      expect(resolvedBar).toHaveAttribute('data-proposal-status', 'cancelled');
    });
    expect(screen.queryByTestId('soul-proposal-approve-btn')).toBeNull();
    firstGetHolder.release?.();
  });
});
