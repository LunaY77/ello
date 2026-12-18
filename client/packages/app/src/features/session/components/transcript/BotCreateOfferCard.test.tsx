import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import { buildSteps } from '../../model/steps';
import { useTranscript } from '../../model/use-transcript';

import { BotCreateOfferCard } from './BotCreateOfferCard';
import { Transcript } from './Transcript';

import { useShell } from '@/features/connection';
import { NewBotDialog } from '@/features/home';
import type { RecordLine } from '@/lib/api';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeOfferNotice(seq: number, name = '发布守门员'): RecordLine {
  return {
    seq,
    kind: 'system.notice',
    data: {
      code: 'bot.create_offer',
      text: `Proposed creating bot ${name}.`,
      metadata: {
        offer_id: 'offer_rel_01',
        proposer_bot_id: 'bot_lead',
        proposer_bot_name: 'lead',
        status: 'pending',
        created_bot_id: null,
        offered_at: '2026-12-12T10:00:00Z',
        proposal: {
          name,
          role: '发版前核验构建与依赖',
          avatar_ref: 'preset:shiba',
          initial_soul: '核验 CI 状态与高危依赖，未经确认不执行发版推送。',
          default_harness_id: 'claude',
          default_model: 'claude-sonnet-4-5',
          default_effort: 'high',
          default_fast: false,
          default_permission_mode: 'accept_edits',
          project_ids: ['proj-ello'],
          tools_config: { web: true, browser: false, terminal: true },
          connector_ids: [],
        },
      },
    },
  };
}

describe('BotCreateOfferCard & steps aggregation', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().closeOverlays();
  });

  it('aggregates bot.create_offer and bot.create_offer.resolved into one latest step', () => {
    const records: RecordLine[] = [
      makeOfferNotice(1),
      {
        seq: 2,
        kind: 'system.notice',
        data: {
          code: 'bot.create_offer.resolved',
          text: 'Bot offer offer_rel_01 updated to created.',
          metadata: {
            offer_id: 'offer_rel_01',
            status: 'created',
            created_bot_id: 'bot_release_01',
            created_bot_name: '发布守门员 Pro',
            created_bot_avatar_ref: 'preset:shiba',
            resolved_at: '2026-12-12T10:01:00Z',
          },
        },
      },
    ];
    const { steps } = buildSteps(records);
    expect(steps).toHaveLength(1);
    const step = steps[0];
    expect(step?.kind).toBe('bot.create_offer');
    if (step?.kind === 'bot.create_offer') {
      expect(step.status).toBe('created');
      expect(step.createdBotId).toBe('bot_release_01');
      expect(step.createdBotName).toBe('发布守门员 Pro');
    }
  });

  it('creates bot directly, morphs to created receipt, and persists dismissed/undo transitions', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-direct',
      title: 'lead',
    });
    const { steps } = buildSteps([makeOfferNotice(1)]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <BotCreateOfferCard step={offerStep} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    const card = await screen.findByTestId('bot-create-offer-card');
    expect(card).toHaveAttribute('data-offer-state', 'pending');
    expect(card).toHaveTextContent('发布守门员');
    expect(card).toHaveTextContent('新 Bot 提议');

    // Expand soul preview
    const soulToggle = within(card).getByTestId('bot-offer-soul-toggle');
    expect(soulToggle).toHaveAttribute('aria-expanded', 'false');
    await user.click(soulToggle);
    expect(soulToggle).toHaveAttribute('aria-expanded', 'true');

    // Dismiss & undo
    await user.click(within(card).getByTestId('bot-offer-dismiss'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'dismissed',
      );
    });
    await user.click(screen.getByTestId('bot-offer-undo'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'pending',
      );
    });

    // Direct create
    await user.click(screen.getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'created',
      );
    });
    expect(backend.bots.some((b) => b.name === '发布守门员')).toBe(true);
    expect(screen.getByTestId('bot-offer-open-chat')).toBeInTheDocument();
  });

  it('opens prefilled NewBotDialog on Edit and switches primary CTA on name conflict', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-edit',
      title: 'lead',
    });
    const existingName = backend.bots[0]?.name ?? 'Dev Lead';
    const { steps } = buildSteps([makeOfferNotice(1, existingName)]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <>
        <BotCreateOfferCard step={offerStep} sessionId={session.id} />
        <NewBotDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    const createBtn = await screen.findByTestId('bot-offer-create');
    await waitFor(() => {
      expect(createBtn).toHaveTextContent('重命名并创建…');
    });

    await user.click(createBtn);
    const dialog = await screen.findByRole('dialog');
    expect(getOverlaysState().newBotOfferDraft?.focusNameOnConflict).toBe(true);
    expect(within(dialog).getByRole('alert')).toHaveTextContent(
      '这个名称已被使用',
    );
  });

  it('renders BotCreateOfferCard in real time on Session SSE system.notice and updates live when resolved', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-live-sse',
      title: 'Live Offer SSE',
    });
    backend.appendOwnerMessage(session.id, '帮我新建一个发布守门员 Bot');

    function LiveOfferTranscript({ sessionId }: { sessionId: string }) {
      const shell = useShell();
      const transcript = useTranscript(sessionId);
      useEffect(() => shell?.openStream(sessionId), [shell, sessionId]);
      return (
        <Transcript
          sessionId={sessionId}
          transcript={transcript}
          outgoing={[]}
          runningRunId={null}
        />
      );
    }

    renderWithProviders(<LiveOfferTranscript sessionId={session.id} />, {
      shell: createTestShell(backend),
    });

    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    expect(screen.queryByTestId('bot-create-offer-card')).toBeNull();

    // Agent 侧落盘 system.notice(bot.create_offer) 并通过 Session SSE 广播
    const notice = makeOfferNotice(0, '实时巡检助手');
    if (notice.kind !== 'system.notice') {
      throw new Error('expected system.notice');
    }
    const offerSeq = backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: notice.data,
    });
    backend.emitSessionEvent(session.id, 'system.notice', {
      code: 'bot.create_offer',
      offer_id: 'offer_rel_01',
      node_id: 'node_offer_live',
      seq: offerSeq,
    });

    const card = await screen.findByTestId('bot-create-offer-card');
    expect(card).toHaveAttribute('data-offer-state', 'pending');
    expect(card).toHaveTextContent('实时巡检助手');

    // 另一端/后端写入 bot.create_offer.resolved 并广播 SSE -> 卡片实时切换为 dismissed
    const resolvedSeq = backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer.resolved',
        text: 'Bot offer offer_rel_01 updated to dismissed.',
        metadata: {
          offer_id: 'offer_rel_01',
          status: 'dismissed',
          resolved_at: '2026-12-18T10:02:00Z',
        },
      },
    });
    backend.emitSessionEvent(session.id, 'system.notice', {
      code: 'bot.create_offer.resolved',
      offer_id: 'offer_rel_01',
      status: 'dismissed',
      seq: resolvedSeq,
    });

    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'dismissed',
      );
    });
  });
});
