import { act, cleanup, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { EventInput } from '../model/event-input';
import type { OutboxRow } from '../model/outbox-placement';
import type { DelegationStep } from '../model/steps';
import {
  INTERRUPTED_OUTPUT,
  toolView,
  type ToolCall,
} from '../model/tool-view';

import { NewSessionView } from './NewSessionView';
import { SessionHeader } from './SessionHeader';
import { SessionView } from './SessionView';
import { ToolBody } from './tools/ToolBodies';
import { ToolRound } from './tools/ToolRound';
import { ApprovalReceipt } from './transcript/ApprovalReceipt';
import { AssistantItemRefChip } from './transcript/AssistantRefChip';
import { RunEnd } from './transcript/Blocks';
import { DelegationStreamRow } from './transcript/DelegationCard';
import {
  DelegationCancel,
  DelegationMore,
  DelegationReceipt,
} from './transcript/DelegationReceipt';
import { OutboxItem } from './transcript/OutboxItem';
import { PendingMessage } from './transcript/PendingMessage';
import { TranscriptErrorBoundary } from './transcript/TranscriptErrorBoundary';
import { UserMessage } from './transcript/UserMessage';

import type { Outgoing } from '@/store/connection';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';
import { timeOfDay } from '@/utils/format';

const CJK_RE = /[\u4e00-\u9fff]/;

function assertZeroChineseInTree(container: HTMLElement): void {
  expect(container.textContent).not.toMatch(CJK_RE);
  for (const el of container.querySelectorAll(
    '[aria-label],[title],[placeholder]',
  )) {
    for (const attr of ['aria-label', 'title', 'placeholder'] as const) {
      const value = el.getAttribute(attr);
      if (value) {
        expect(value, `${attr}="${value}"`).not.toMatch(CJK_RE);
      }
    }
  }
}

function ExplodingChild(): never {
  throw new Error('boom');
}

describe('features/session English locale regression (zero Chinese residue)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('en');
  });

  afterEach(() => {
    cleanup();
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders NewSessionView and SessionHeader cleanly in English', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '' });
    session.session_kind = 'workflow';
    const shell = createTestShell(backend);

    const view1 = renderWithProviders(<NewSessionView />, { shell });
    expect(await screen.findByText('How can I help?')).toBeInTheDocument();
    await act(async () => {
      await Promise.resolve();
    });
    assertZeroChineseInTree(view1.container);
    view1.unmount();

    const view2 = renderWithProviders(<SessionHeader session={session} />, {
      shell,
    });
    expect(await screen.findByText('Workflow')).toBeInTheDocument();
    expect(screen.getByText('New conversation')).toBeInTheDocument();
    await act(async () => {
      await Promise.resolve();
    });
    assertZeroChineseInTree(view2.container);
  });

  it('renders SessionView missing and error states cleanly in English', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    const missingView = renderWithProviders(
      <SessionView sessionId="nonexistent-session" />,
      { route: '/s/nonexistent-session', shell },
    );
    expect(
      await screen.findByText('Conversation not found'),
    ).toBeInTheDocument();
    assertZeroChineseInTree(missingView.container);
    missingView.unmount();

    const session = backend.addSession({ title: 'Release check' });
    backend.failNext(
      (req) => req.path === `/v1/sessions/${session.id}/records`,
      { status: 500, code: 'INTERNAL_ERROR' },
    );
    const errorView = renderWithProviders(
      <SessionView sessionId={session.id} />,
      { route: `/s/${session.id}`, shell },
    );
    expect(
      await screen.findByText(/Failed to load transcript/),
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
    assertZeroChineseInTree(errorView.container);
  });

  it('renders ToolRound and ToolBody variants cleanly in English', async () => {
    const user = userEvent.setup();
    const calls: ToolCall[] = [
      {
        callId: 't-read',
        name: 'read',
        arguments: JSON.stringify({ file_path: 'src/index.ts' }),
        output: 'ok',
        outcome: 'success',
        metadata: {
          path: 'src/index.ts',
          start_line: 1,
          num_lines: 10,
          total_lines: 42,
        },
      },
      {
        callId: 't-glob',
        name: 'glob',
        arguments: JSON.stringify({ pattern: '*.ts' }),
        output: 'ok',
        outcome: 'success',
        metadata: {
          paths: Array.from({ length: 22 }, (_, i) => `file-${i}.ts`),
          total: 22,
        },
      },
      {
        callId: 't-skill',
        name: 'skill',
        arguments: JSON.stringify({ skill: 'review' }),
        output: 'ok',
        outcome: 'success',
        metadata: { level: 'project' },
      },
      {
        callId: 't-bash-fail',
        name: 'bash',
        arguments: JSON.stringify({ command: 'exit 2' }),
        output: 'err',
        outcome: 'success',
        metadata: { stdout: 'out', stderr: 'err', exit_code: 2 },
      },
      {
        callId: 't-interrupted',
        name: 'bash',
        arguments: JSON.stringify({ command: 'sleep 10' }),
        output: INTERRUPTED_OUTPUT,
        outcome: 'failed',
        metadata: null,
      },
      {
        callId: 't-cancelled',
        name: 'bash',
        arguments: JSON.stringify({ command: 'npm test' }),
        output: 'cancelled',
        outcome: 'failed',
        metadata: { code: 'B2003', message: 'cancelled' },
      },
    ];

    const [readCall, globCall, skillCall, bashFailCall] = calls;
    if (!readCall || !globCall || !skillCall || !bashFailCall) {
      throw new Error('Expected sample tool calls');
    }

    const { container } = renderWithProviders(
      <div>
        <ToolRound sessionId="s-en" roundKey="r-1" calls={calls} />
        <ToolBody view={toolView(readCall, 'en')} call={readCall} />
        <ToolBody view={toolView(globCall, 'en')} call={globCall} />
        <ToolBody view={toolView(skillCall, 'en')} call={skillCall} />
        <ToolBody view={toolView(bashFailCall, 'en')} call={bashFailCall} />
      </div>,
    );

    expect(screen.getByText('6 tool calls')).toBeInTheDocument();
    expect(screen.getByText('Lines 1–10 of 42')).toBeInTheDocument();
    expect(screen.getByText('22 items total')).toBeInTheDocument();
    expect(screen.getByText('review · Project')).toBeInTheDocument();
    expect(screen.getByText('Exit code 2')).toBeInTheDocument();

    // Expand group to verify inner rows (running/interrupted/cancelled/failed)
    await user.click(screen.getByRole('button', { name: /6 tool calls/ }));
    expect(screen.getByText('Interrupted')).toBeInTheDocument();
    assertZeroChineseInTree(container);
  });

  it('renders transcript receipts, delegations, outbox, pending messages, chips, and error boundary cleanly in English', async () => {
    const consoleErrSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);

    const approvalInput: EventInput = {
      kind: 'approval.answered',
      attrs: {},
      body: 'Long execution output '.repeat(12),
      files: [],
      schedule: null,
      carried: [],
      sentBefore: [],
      continuation: false,
      delegation: null,
      approval: {
        callId: 'call_1',
        status: 'failed',
        id: 42,
        decision: 'allowed',
      },
    };

    const delegationStep: DelegationStep = {
      kind: 'delegation',
      key: 'del-1',
      turn: false,
      direction: 'outgoing',
      purpose: 'handoff',
      agent: 'reviewer',
      assignedBotHandle: 'reviewer',
      childSessionId: 's-child',
      error: '分派失败',
      at: '2026-12-20T14:20:00Z',
      subDelegationCount: 2,
      rounds: [
        {
          callId: 'c1',
          task: 'Audit the release branch',
          args: '{}',
          approval: null,
          error: '分派失败',
          done: null,
          queuedBehind: null,
        },
        {
          callId: 'c2',
          task: 'Also verify dark mode contrast',
          args: '{}',
          approval: { id: 'inb-2', state: 'waiting' },
          error: null,
          done: null,
          queuedBehind: null,
        },
      ],
    };

    const doneInput: EventInput = {
      kind: 'delegation.done',
      attrs: {},
      body: 'Line 1\nLine 2\nLine 3\nLine 4',
      files: [],
      schedule: null,
      carried: [],
      sentBefore: [],
      continuation: false,
      delegation: {
        callId: 'c1',
        status: 'completed',
        agent: 'reviewer',
        childSessionId: 's-child',
      },
      approval: null,
    };

    const outboxRow: OutboxRow = {
      id: 'ob-1',
      kind: 'proactive',
      channel: 'feishu',
      status: 'uncertain',
      text: 'Nightly report finished.',
      not_before: '2026-12-20T15:00:00Z',
      error: null,
      parts: [{ status: 'uncertain' }, { status: 'sent' }],
      created_at: '2026-12-20T14:00:00Z',
    };

    const failedOutgoing: Outgoing = {
      clientId: 'cli-1',
      sessionId: 's-en',
      inputId: null,
      text: 'Hello from English UI',
      attachments: [],
      status: 'failed',
      error: { text: 'Network error', code: null, detail: null },
      createdAt: Date.now(),
    };

    try {
      const { container } = renderWithProviders(
        <div>
          <ApprovalReceipt
            sessionId="s-en"
            stepKey="ap-1"
            input={approvalInput}
            at="2026-12-20T14:20:00Z"
          />
          <DelegationStreamRow step={delegationStep} defaultExpanded />
          <DelegationMore
            agent="reviewer"
            task="Follow up check"
            childSessionId={null}
            error={null}
            approval={{ id: 'inb-d', state: 'denied' }}
            args="{}"
          />
          <DelegationCancel
            step={{
              kind: 'delegation.cancel',
              key: 'dc-1',
              turn: false,
              childSessionId: 's-child',
              args: '{}',
              was: 'queued',
              cancelled: true,
              withdrawn: true,
              receiptCancelled: false,
              error: null,
              approval: null,
            }}
          />
          <DelegationReceipt
            sessionId="s-en"
            stepKey="dr-1"
            input={doneInput}
            at="2026-12-20T14:25:00Z"
          />
          <OutboxItem
            row={outboxRow}
            now={Date.parse('2026-12-20T14:30:00Z')}
            onResolve={() => Promise.resolve()}
          />
          <PendingMessage item={failedOutgoing} />
          <UserMessage
            text="Check this"
            channel="feishu"
            carried={[{ sentAt: '2026-12-20 14:00', text: 'Previous note' }]}
          />
          <AssistantItemRefChip
            itemId="wi-1"
            number={12}
            title="Ship i18n guard"
            status="in_progress"
          />
          <TranscriptErrorBoundary resetKey="k1">
            <ExplodingChild />
          </TranscriptErrorBoundary>
        </div>,
      );

      expect(
        screen.getByText('You approved #42, but execution failed'),
      ).toBeInTheDocument();
      expect(screen.getByText(/reviewer completed/)).toBeInTheDocument();
      expect(screen.getByText('View session')).toBeInTheDocument();
      expect(screen.getByText('Message from Ello')).toBeInTheDocument();
      expect(screen.getByText('Mark as sent')).toBeInTheDocument();
      expect(
        screen.getByText('Failed to send: Network error'),
      ).toBeInTheDocument();
      expect(screen.getByText('From Feishu')).toBeInTheDocument();
      expect(
        screen.getByText('Failed to render this entry'),
      ).toBeInTheDocument();
      await act(async () => {
        await Promise.resolve();
      });
      assertZeroChineseInTree(container);
    } finally {
      consoleErrSpy.mockRestore();
    }
  });

  it('renders TranscriptErrorBoundary fallback safely with standalone render', () => {
    const consoleErrSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);
    try {
      const { container } = render(
        <TranscriptErrorBoundary resetKey="standalone">
          <ExplodingChild />
        </TranscriptErrorBoundary>,
      );
      expect(
        screen.getByText('Failed to render this entry'),
      ).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
      assertZeroChineseInTree(container);
    } finally {
      consoleErrSpy.mockRestore();
    }
  });

  it('formats RunEnd and RunErrorCard timestamps with the active English locale', () => {
    const sampleAt = '2026-12-20T14:25:00Z';
    const expectedTime = timeOfDay(sampleAt, 'en');
    expect(expectedTime).toMatch(/\b(?:AM|PM)$/);

    const { container } = render(
      <div>
        <RunEnd
          step={{
            kind: 'run.ended',
            key: 're-cancel',
            turn: false,
            runId: 'run-cancel',
            startedAt: null,
            status: 'cancelled',
            errorCode: null,
            errorMessage: null,
            text: '',
            changedFiles: [],
            at: sampleAt,
          }}
        />
        <RunEnd
          step={{
            kind: 'run.ended',
            key: 're-interrupt',
            turn: false,
            runId: 'run-interrupt',
            startedAt: null,
            status: 'interrupted',
            errorCode: null,
            errorMessage: null,
            text: '',
            changedFiles: [],
            at: sampleAt,
          }}
        />
        <RunEnd
          step={{
            kind: 'run.ended',
            key: 're-fail',
            turn: false,
            runId: 'run-fail',
            startedAt: null,
            status: 'failed',
            errorCode: 'INTERNAL_ERROR',
            errorMessage: 'Model request failed',
            text: '',
            changedFiles: [],
            at: sampleAt,
          }}
        />
      </div>,
    );

    expect(
      screen.getByText(`Run cancelled · ${expectedTime}`),
    ).toBeInTheDocument();
    expect(
      screen.getByText(`Run interrupted by restart · ${expectedTime}`),
    ).toBeInTheDocument();
    expect(screen.getByText(expectedTime)).toBeInTheDocument();
    assertZeroChineseInTree(container);
  });
});
