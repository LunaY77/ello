import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import type { BotCreateOfferStep } from '../../model/step-types';
import { buildSteps, parseOfferStatus } from '../../model/steps';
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

  it('creates bot atomically on direct click and treats dismissed as read-only terminal without undo', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-direct',
      title: 'lead',
    });
    const offerLine = makeOfferNotice(1);
    backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: offerLine.data,
    });
    const { steps } = buildSteps([offerLine]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    const first = renderWithProviders(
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

    // Direct create via atomic resolveBotOffer (zero client POST /v1/bots)
    await user.click(screen.getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'created',
      );
    });
    expect(backend.bots.some((b) => b.name === '发布守门员')).toBe(true);
    expect(
      backend.requests.some(
        (r) => r.method === 'POST' && r.path === '/v1/bots',
      ),
    ).toBe(false);
    expect(screen.getByTestId('bot-offer-open-chat')).toBeInTheDocument();
    first.unmount();

    // Dismissing a second pending offer transitions to read-only terminal with no undo
    const dismissLine = makeOfferNotice(2, '临时巡检员');
    if (
      dismissLine.kind === 'system.notice' &&
      dismissLine.data.metadata &&
      typeof dismissLine.data.metadata === 'object'
    ) {
      dismissLine.data.metadata.offer_id = 'offer_dismiss_01';
    }
    const { steps: dismissSteps } = buildSteps([dismissLine]);
    const dismissStep = dismissSteps[0];
    if (dismissStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <BotCreateOfferCard step={dismissStep} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );
    await user.click(await screen.findByTestId('bot-offer-dismiss'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'dismissed',
      );
    });
    expect(screen.queryByTestId('bot-offer-undo')).toBeNull();
    expect(screen.queryByTestId('bot-offer-create')).toBeNull();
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

  it('supports AGY proposals on display, direct create, and edit dialog without tool toggles', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-agy',
      title: 'lead',
    });

    const makeAgyNotice = (
      seq: number,
      offerId: string,
      name: string,
    ): RecordLine => ({
      seq,
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer',
        text: `Proposed creating bot ${name}.`,
        metadata: {
          offer_id: offerId,
          proposer_bot_id: 'bot_lead',
          proposer_bot_name: 'lead',
          status: 'pending',
          created_bot_id: null,
          offered_at: '2026-12-19T09:00:00Z',
          proposal: {
            name,
            role: '离线分析助手',
            avatar_ref: 'preset:shiba',
            initial_soul: '专注本地分析与代码核验。',
            default_harness_id: 'agy',
            default_effort: 'medium',
            default_fast: false,
            default_permission_mode: 'accept_edits',
            project_ids: [],
            connector_ids: [],
          },
        },
      },
    });

    const directNotice = makeAgyNotice(1, 'offer_agy_direct', 'agy-direct-bot');
    backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: directNotice.data,
    });
    const { steps: directSteps } = buildSteps([directNotice]);
    const directStep = directSteps[0];
    if (directStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    const { unmount } = renderWithProviders(
      <BotCreateOfferCard step={directStep} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    const card = await screen.findByTestId('bot-create-offer-card');
    expect(card).not.toHaveTextContent('工具 ·');

    await user.click(within(card).getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'created',
      );
    });

    const directBot = backend.bots.find((b) => b.name === 'agy-direct-bot');
    expect(directBot?.default_harness_id).toBe('agy');

    unmount();

    const editNotice = makeAgyNotice(2, 'offer_agy_edit', 'agy-edit-bot');
    backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: editNotice.data,
    });
    const { steps: editSteps } = buildSteps([editNotice]);
    const editStep = editSteps[0];
    if (editStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <>
        <BotCreateOfferCard step={editStep} sessionId={session.id} />
        <NewBotDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    await user.click(await screen.findByTestId('bot-offer-edit'));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).queryByTestId('new-bot-tools-trigger')).toBeNull();
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'agy-edit-bot')).toBe(true);
    });
    const editedBot = backend.bots.find((b) => b.name === 'agy-edit-bot');
    expect(editedBot?.default_harness_id).toBe('agy');
  });

  it('renders pending connector_ids and avoids duplicating # Name soul heading when creating offered bot', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const connectorId = backend.connectors[0]?.id ?? 'conn_github';
    const session = backend.addSession({
      id: 'sess-offer-connectors',
      title: 'Bot Offer Verification',
    });

    const offerLine: RecordLine = {
      seq: 1,
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer',
        text: 'Proposed bot.',
        metadata: {
          offer_id: 'offer_pending_conn',
          proposer_bot_id: 'bot_lead',
          proposer_bot_name: 'lead',
          status: 'pending',
          created_bot_id: null,
          offered_at: '2026-12-20T01:00:00Z',
          proposal: {
            name: 'PR 巡检员',
            role: '巡检 PR 与连接器',
            avatar_ref: 'preset:shiba',
            initial_soul: '# PR 巡检员\n\n严格核对 CI 状态。',
            default_harness_id: 'claude',
            default_effort: 'medium',
            default_fast: false,
            default_permission_mode: 'accept_edits',
            project_ids: [],
            connector_ids: [connectorId],
          },
        },
      },
    };
    backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: offerLine.data,
    });
    const { steps } = buildSteps([offerLine]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer') {
      throw new Error('expected bot.create_offer');
    }

    const shell = createTestShell(backend);
    renderWithProviders(
      <BotCreateOfferCard step={offerStep} sessionId={session.id} />,
      { shell },
    );

    expect(await screen.findByTestId('bot-offer-connectors')).toHaveTextContent(
      /待授权连接器/,
    );

    await user.click(screen.getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'PR 巡检员')).toBe(true);
    });
    const createdBot = backend.bots.find((b) => b.name === 'PR 巡检员');
    if (!createdBot) throw new Error('expected createdBot');
    expect(backend.souls[createdBot.id]).toBe(
      '# PR 巡检员\n\n严格核对 CI 状态。\n',
    );
    expect(
      backend.requests.some(
        (r) => r.method === 'POST' && r.path === '/v1/bots',
      ),
    ).toBe(false);
  });

  it('supports atomic server-side ResolveBotOffer returning created_bot_id without extra client POST /v1/bots', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-atomic',
      title: 'Atomic Offer Verification',
    });

    const offerLine: RecordLine = {
      seq: 1,
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer',
        text: 'Proposed atomic bot.',
        metadata: {
          offer_id: 'offer_atomic_01',
          proposer_bot_id: 'bot_lead',
          proposer_bot_name: 'lead',
          status: 'pending',
          created_bot_id: null,
          offered_at: '2026-12-20T02:00:00Z',
          proposal: {
            name: '原子巡检官',
            role: '服务端单事务创建测试',
            avatar_ref: 'preset:shiba',
            initial_soul: '直接走原子接口创建。',
            default_harness_id: 'claude',
            default_effort: 'medium',
            default_fast: false,
            default_permission_mode: 'accept_edits',
            project_ids: [],
            connector_ids: ['conn_feishu_1', 'conn_github_1'],
          },
        },
      },
    };
    const { steps } = buildSteps([offerLine]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer') {
      throw new Error('expected bot.create_offer');
    }

    const baseShell = createTestShell(backend);
    const baseFetch = baseShell.shellOptions.fetch;
    const resolvePayloads: Array<Record<string, unknown>> = [];
    const atomicShell = {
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
          if (
            init?.method === 'POST' &&
            url.includes('/bot-offers/offer_atomic_01')
          ) {
            const parsed =
              typeof init.body === 'string'
                ? (JSON.parse(init.body) as Record<string, unknown>)
                : {};
            resolvePayloads.push(parsed);
            return new Response(
              JSON.stringify({
                offer_id: 'offer_atomic_01',
                status: 'accepted',
                created_bot_id: 'bot_atomic_created_99',
                created_bot_name: '原子巡检官',
                created_bot_avatar_ref: 'preset:shiba',
                resolved_at: '2026-12-20T02:00:05Z',
              }),
              {
                status: 200,
                headers: { 'Content-Type': 'application/json' },
              },
            );
          }
          if (!baseFetch) throw new Error('missing baseFetch');
          return await baseFetch(input, init);
        },
      },
    };

    renderWithProviders(
      <BotCreateOfferCard step={offerStep} sessionId={session.id} />,
      { shell: atomicShell },
    );

    expect(
      await screen.findByTestId('bot-offer-connector-conn_feishu_1'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('bot-offer-connector-conn_github_1'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'created',
      );
    });
    expect(resolvePayloads).toEqual([{ action: 'accept' }]);
    expect(
      backend.requests.some(
        (r) => r.method === 'POST' && r.path === '/v1/bots',
      ),
    ).toBe(false);
    expect(screen.getByTestId('bot-offer-open-chat')).toBeInTheDocument();

    // Verify steps.ts normalizes server-persisted status='accepted' to 'created'
    const resolvedLine: RecordLine = {
      seq: 2,
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer.resolved',
        text: 'Bot offer accepted.',
        metadata: {
          offer_id: 'offer_atomic_01',
          status: 'accepted',
          created_bot_id: 'bot_atomic_created_99',
          created_bot_name: '原子巡检官',
          created_bot_avatar_ref: 'preset:shiba',
        },
      },
    };
    const rebuilt = buildSteps([offerLine, resolvedLine]);
    const rebuiltStep = rebuilt.steps[0];
    expect(rebuiltStep?.kind).toBe('bot.create_offer');
    if (rebuiltStep?.kind === 'bot.create_offer') {
      expect(rebuiltStep.status).toBe('created');
      expect(rebuiltStep.createdBotId).toBe('bot_atomic_created_99');
    }
  });

  it('never maps cancelled/dismissed/rejected/expired/superseded/unknown statuses to pending, syncs live inbox cancellation, and never calls POST /v1/bots on 409', async () => {
    // 1. Exhaustive status parser verification
    expect(parseOfferStatus('pending')).toBe('pending');
    expect(parseOfferStatus('accepted')).toBe('created');
    expect(parseOfferStatus('approved')).toBe('created');
    expect(parseOfferStatus('created')).toBe('created');
    expect(parseOfferStatus('cancelled')).toBe('cancelled');
    expect(parseOfferStatus('dismissed')).toBe('dismissed');
    expect(parseOfferStatus('rejected')).toBe('rejected');
    expect(parseOfferStatus('expired')).toBe('expired');
    expect(parseOfferStatus('superseded')).toBe('superseded');
    expect(parseOfferStatus('unknown_status')).toBe('cancelled');

    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-cancel-409',
      title: 'lead',
    });

    const makeOffer = (
      offerId: string,
      name: string,
      status = 'pending',
    ): BotCreateOfferStep => {
      const line: RecordLine = {
        seq: 1,
        kind: 'system.notice',
        data: {
          code: 'bot.create_offer',
          text: `Proposed creating bot ${name}.`,
          metadata: {
            offer_id: offerId,
            inbox_item_id: offerId,
            proposer_bot_id: 'bot_lead',
            proposer_bot_name: 'lead',
            status,
            created_bot_id: null,
            offered_at: '2026-12-20T03:00:00Z',
            proposal: {
              name,
              role: '巡检助手',
              avatar_ref: 'preset:shiba',
              initial_soul: '巡检。',
              default_harness_id: 'claude',
              default_effort: 'medium',
              default_fast: false,
              default_permission_mode: 'accept_edits',
              project_ids: [],
              connector_ids: [],
            },
          },
        },
      };
      const built = buildSteps([line]).steps[0];
      if (built?.kind !== 'bot.create_offer') {
        throw new Error('expected bot.create_offer');
      }
      return built;
    };

    // 2. Cancelled offer in SQLite inbox_items immediately renders read-only even if transcript step still says pending
    backend.inbox.push({
      id: 'offer_cancelled_inbox',
      kind: 'bot_offer',
      state: 'cancelled',
      outcome: 'dismissed',
      bot_id: 'bot_lead',
      session_id: session.id,
      run_id: null,
      title: 'Create Bot',
      summary: 'Cancelled offer',
      payload: {},
      resolution: { status: 'cancelled' },
      created_at: backend.stamp(),
      resolved_at: backend.stamp(),
      expires_at: null,
      revision: 2,
    });
    const stalePendingStep = makeOffer('offer_cancelled_inbox', '已取消巡检员');
    const cancelledRender = renderWithProviders(
      <BotCreateOfferCard step={stalePendingStep} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'cancelled',
      );
    });
    expect(screen.getByTestId('bot-create-offer-card')).toHaveTextContent(
      '已取消创建提议',
    );
    expect(screen.queryByTestId('bot-offer-create')).toBeNull();
    expect(screen.queryByTestId('bot-offer-edit')).toBeNull();
    expect(screen.queryByTestId('bot-offer-dismiss')).toBeNull();
    cancelledRender.unmount();

    // 3. Backend returning 409 Conflict preserves zero POST /v1/bots calls and refreshes inbox state
    const conflictStep = makeOffer('offer_conflict_409', '冲突检测官');
    backend.inbox.push({
      id: 'offer_conflict_409',
      kind: 'bot_offer',
      state: 'pending',
      bot_id: 'bot_lead',
      session_id: session.id,
      run_id: null,
      title: 'Create Bot',
      summary: 'Conflict offer',
      args_hash: 'hash_offer_409',
      payload: {},
      resolution: null,
      created_at: backend.stamp(),
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    const baseShell = createTestShell(backend);
    const baseFetch = baseShell.shellOptions.fetch;
    let conflictResolveCalls = 0;
    let firstGetHeld = false;
    const firstGetHolder: { release?: () => void } = {};
    const conflictShell = {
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
            url.endsWith('/v1/inbox/offer_conflict_409') &&
            !firstGetHeld
          ) {
            firstGetHeld = true;
            // Deterministically hold the initial GET in-flight (state.data === undefined)
            // until cancelled by 409 recovery, covering the TanStack Query v5 reuse race.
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
            url.includes('/bot-offers/offer_conflict_409')
          ) {
            conflictResolveCalls += 1;
            const row = backend.inbox.find(
              (i) => i.id === 'offer_conflict_409',
            );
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
                detail: 'Offer already cancelled',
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
      <BotCreateOfferCard step={conflictStep} sessionId={session.id} />,
      { shell: conflictShell },
    );
    const botsBeforeConflict = backend.requests.filter(
      (r) => r.method === 'POST' && r.path === '/v1/bots',
    ).length;

    await user.click(await screen.findByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(conflictResolveCalls).toBe(1);
    });
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'cancelled',
      );
    });
    firstGetHolder.release?.();
    expect(
      backend.requests.filter(
        (r) => r.method === 'POST' && r.path === '/v1/bots',
      ),
    ).toHaveLength(botsBeforeConflict);
  });
});
