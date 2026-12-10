import { QueryClient } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { OutgoingDeliveryService } from './outgoing-delivery-service';
import { queryKeys } from './query-keys';

import { ApiError, type ApiClient, type Session } from '@/lib/api';
import { getConnectionState, resetConnectionState } from '@/store/connection';
import { createSessionRecord, SEED_BOT_IDS } from '@/testing/fake-seed';

function makeHomeSession(botId: string, sessionId: string): Session {
  return createSessionRecord(
    {
      id: sessionId,
      bot_id: botId,
      bot_handle: 'bot',
      session_kind: 'home',
      project_id: null,
      worktree_id: null,
      title: '',
    },
    '2026-06-01T00:00:00Z',
  );
}

describe('OutgoingDeliveryService (P0-6 HOME_SESSION_EXISTS & bot_id isolation)', () => {
  beforeEach(() => {
    resetConnectionState();
  });

  it('reuses cached home_session_id proactively without calling POST /v1/sessions', async () => {
    const queryClient = new QueryClient();
    const homeSession = makeHomeSession(
      SEED_BOT_IDS.researcher,
      'home-researcher',
    );
    queryClient.setQueryData(queryKeys.session(homeSession.id), homeSession);
    queryClient.setQueryData(queryKeys.botDetail(SEED_BOT_IDS.researcher), {
      id: SEED_BOT_IDS.researcher,
      home_session_id: homeSession.id,
    });

    const createSession = vi.fn();
    const sendMessage = vi.fn().mockResolvedValue({
      input_id: 'inp_1',
      delivery_mode: 'immediate',
    });
    const api = {
      createSession,
      sendMessage,
      getSession: vi.fn().mockResolvedValue(homeSession),
      getBot: vi.fn(),
      listSessions: vi.fn(),
    } as unknown as ApiClient;

    const controller = new AbortController();
    const service = new OutgoingDeliveryService({
      api,
      queryClient,
      signal: controller.signal,
      onUnauthorized: vi.fn(),
    });

    const res = await service.sendNew(
      {
        bot_id: SEED_BOT_IDS.researcher,
        session_kind: 'home',
        title: '',
      },
      '你好 Researcher',
    );

    expect(createSession).not.toHaveBeenCalled();
    expect(sendMessage).toHaveBeenCalledTimes(1);
    expect(sendMessage.mock.calls[0]?.[0]).toBe('home-researcher');
    expect(res.session?.id).toBe('home-researcher');
    expect(res.session?.bot_id).toBe(SEED_BOT_IDS.researcher);
  });

  it('recovers transparently when POST /v1/sessions returns 409 HOME_SESSION_EXISTS', async () => {
    const queryClient = new QueryClient();
    const existingHome = makeHomeSession(
      SEED_BOT_IDS.dailyBrief,
      'sess_home_daily_409',
    );

    const createSession = vi
      .fn()
      .mockRejectedValue(
        new ApiError(
          409,
          'HOME_SESSION_EXISTS',
          `Bot '${SEED_BOT_IDS.dailyBrief}' already has an active home session '${existingHome.id}'.`,
        ),
      );
    const getSession = vi.fn().mockResolvedValue(existingHome);
    const sendMessage = vi.fn().mockResolvedValue({
      input_id: 'inp_409_recovered',
      delivery_mode: 'immediate',
    });
    const api = {
      createSession,
      getSession,
      sendMessage,
      getBot: vi.fn(),
      listSessions: vi.fn(),
    } as unknown as ApiClient;

    const controller = new AbortController();
    const service = new OutgoingDeliveryService({
      api,
      queryClient,
      signal: controller.signal,
      onUnauthorized: vi.fn(),
    });

    const res = await service.sendNew(
      {
        bot_id: SEED_BOT_IDS.dailyBrief,
        session_kind: 'home',
        title: '',
      },
      '早报总结一下',
    );

    expect(createSession).toHaveBeenCalledTimes(1);
    expect(getSession).toHaveBeenCalledWith(
      'sess_home_daily_409',
      controller.signal,
    );
    expect(sendMessage).toHaveBeenCalledTimes(1);
    expect(sendMessage.mock.calls[0]?.[0]).toBe('sess_home_daily_409');
    expect(res.session?.id).toBe('sess_home_daily_409');
    const outgoingList = Object.values(getConnectionState().outgoing);
    expect(outgoingList.some((o) => o.status === 'failed')).toBe(false);
  });

  it('switches bot context cleanly without leaking previous bot_id or home_session_id', async () => {
    const queryClient = new QueryClient();
    const homeA = makeHomeSession(SEED_BOT_IDS.devLead, 'home-dev-lead');
    const homeB = makeHomeSession(SEED_BOT_IDS.researcher, 'home-researcher');
    queryClient.setQueryData(queryKeys.session(homeA.id), homeA);
    queryClient.setQueryData(queryKeys.session(homeB.id), homeB);
    queryClient.setQueryData(queryKeys.botDetail(SEED_BOT_IDS.devLead), {
      id: SEED_BOT_IDS.devLead,
      home_session_id: homeA.id,
    });
    queryClient.setQueryData(queryKeys.botDetail(SEED_BOT_IDS.researcher), {
      id: SEED_BOT_IDS.researcher,
      home_session_id: homeB.id,
    });

    const sendMessage = vi.fn().mockResolvedValue({
      input_id: 'inp_ok',
      delivery_mode: 'immediate',
    });
    const api = {
      createSession: vi.fn(),
      sendMessage,
      getSession: vi.fn(),
      getBot: vi.fn(),
      listSessions: vi.fn(),
    } as unknown as ApiClient;

    const controller = new AbortController();
    const service = new OutgoingDeliveryService({
      api,
      queryClient,
      signal: controller.signal,
      onUnauthorized: vi.fn(),
    });

    const resA = await service.sendNew(
      { bot_id: SEED_BOT_IDS.devLead, session_kind: 'home', title: '' },
      '问 Bot A',
    );
    const resB = await service.sendNew(
      { bot_id: SEED_BOT_IDS.researcher, session_kind: 'home', title: '' },
      '问 Bot B',
    );

    expect(resA.session?.id).toBe('home-dev-lead');
    expect(resA.session?.bot_id).toBe(SEED_BOT_IDS.devLead);
    expect(resB.session?.id).toBe('home-researcher');
    expect(resB.session?.bot_id).toBe(SEED_BOT_IDS.researcher);
    expect(sendMessage.mock.calls[0]?.[0]).toBe('home-dev-lead');
    expect(sendMessage.mock.calls[1]?.[0]).toBe('home-researcher');
  });
});
