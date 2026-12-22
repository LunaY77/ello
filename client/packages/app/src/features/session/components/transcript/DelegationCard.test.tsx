import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Route, Routes, useParams } from 'react-router';
import { describe, expect, it } from 'vitest';

import { eventInput } from '../../model/event-input';
import type { DelegationStep } from '../../model/steps';

import { DelegationCard } from './DelegationCard';

import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function SessionEcho() {
  const { sessionId } = useParams();
  return <div data-testid="navigated-session">session:{sessionId}</div>;
}

function BotEcho() {
  const { botId } = useParams();
  return <div data-testid="navigated-bot">bot:{botId}</div>;
}

function renderWithRoutes(step: DelegationStep, backend: FakeBackend) {
  return renderWithProviders(
    <Routes>
      <Route path="/" element={<DelegationCard step={step} />} />
      <Route path="/s/:sessionId" element={<SessionEcho />} />
      <Route path="/b/:botId" element={<BotEcho />} />
    </Routes>,
    {
      route: '/',
      shell: createTestShell(backend),
    },
  );
}

describe('DelegationCard origin session jump', () => {
  it('jumps directly to origin session when clicking sender avatar or bot name', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const senderBot = backend.bots[0];
    expect(senderBot).toBeDefined();
    const senderBotId = senderBot?.id ?? 'bot_alpha';

    const parsed = eventInput(
      `[mail:reply] from=${senderBotId} from_session_id=sess_origin_42 msg_id=bmsg_42\n{"body":"已核对完成，可以合并"}`,
      undefined,
      'mailbox',
    );

    const step: DelegationStep = {
      kind: 'delegation',
      key: 'mail-42',
      turn: false,
      direction: 'incoming',
      agent: parsed.incomingDelegation?.originBotHandle ?? senderBotId,
      originBotId: parsed.incomingDelegation?.fromBotId ?? senderBotId,
      originBotHandle:
        parsed.incomingDelegation?.originBotHandle ?? senderBotId,
      originSessionId: parsed.incomingDelegation?.originSessionId ?? null,
      childSessionId: null,
      detailBody: parsed.body,
      error: null,
      rounds: [
        {
          callId: 'mail-42',
          task: parsed.body,
          queuedBehind: null,
          done: null,
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    };

    const firstRender = renderWithRoutes(step, backend);

    // 正文为干净纯文本，不含裸 JSON
    expect(screen.getByTestId('delegation-summary')).toHaveTextContent(
      '已核对完成，可以合并',
    );
    const link = screen.getByTestId('delegation-bot-link');
    expect(link).toHaveAttribute('href', '/s/sess_origin_42');

    // 点击发送方头像直跳原会话
    await user.click(screen.getByTestId('delegation-sender-avatar'));
    expect(screen.getByTestId('navigated-session')).toHaveTextContent(
      'session:sess_origin_42',
    );
    firstRender.unmount();

    // 点击发送方 Bot 名称同样直跳原会话
    renderWithRoutes(step, backend);
    await user.click(screen.getByTestId('delegation-bot-link'));
    expect(screen.getByTestId('navigated-session')).toHaveTextContent(
      'session:sess_origin_42',
    );
  });

  it('falls back to Bot Home only when originSessionId is missing', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const legacyBotId = backend.bots[0]?.id ?? 'bot_legacy';

    const step: DelegationStep = {
      kind: 'delegation',
      key: 'mail-legacy',
      turn: false,
      direction: 'incoming',
      agent: legacyBotId,
      originBotId: legacyBotId,
      originBotHandle: legacyBotId,
      originSessionId: null,
      childSessionId: null,
      detailBody: '历史旧消息没有 from_session_id',
      error: null,
      rounds: [
        {
          callId: 'mail-legacy',
          task: '历史旧消息没有 from_session_id',
          queuedBehind: null,
          done: null,
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    };

    renderWithRoutes(step, backend);

    const link = screen.getByTestId('delegation-bot-link');
    expect(link).toHaveAttribute(
      'href',
      `/b/${encodeURIComponent(legacyBotId)}`,
    );

    await user.click(link);
    expect(screen.getByTestId('navigated-bot')).toHaveTextContent(
      `bot:${legacyBotId}`,
    );
  });
});
