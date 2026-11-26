import { screen, within } from '@testing-library/react';
import axe from 'axe-core';
import { describe, expect, it } from 'vitest';

import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { Transcript } from './Transcript';

import type { RecordLine } from '@/lib/api';
import type { Outgoing } from '@/store/shell';
import { demoRecords, RecordBuilder } from '@/testing/record-builder';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function loaded(
  records: readonly RecordLine[],
  patch: Partial<TranscriptData> = {},
): TranscriptData {
  return {
    records: [...records],
    firstSeq: records[0]?.seq ?? null,
    lastSeq: records.at(-1)?.seq ?? null,
    hasMoreBefore: false,
    status: 'ready',
    error: null,
    loadingOlder: false,
    olderError: null,
    loadOlder: () => Promise.resolve(),
    reload: () => undefined,
    ...patch,
  };
}

const show = (
  records: readonly RecordLine[],
  options: {
    outgoing?: Outgoing[];
    running?: string | null;
    patch?: Partial<TranscriptData>;
  } = {},
) =>
  renderWithProviders(
    <Transcript
      sessionId="s-demo"
      transcript={loaded(records, options.patch)}
      outgoing={options.outgoing ?? []}
      runningRunId={options.running ?? null}
    />,
  );

describe('Transcript', () => {
  it('shows the owner message, collapses reads and expands edits with a diff', () => {
    show(demoRecords());
    const log = screen.getByRole('log', { name: '对话' });
    expect(
      within(log).getByText(/看看 auth\.py 里 token 过期/),
    ).toBeInTheDocument();
    // 事件头不显示。
    expect(log).not.toHaveTextContent('<event');
    expect(screen.getByRole('button', { name: /^read/ })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    expect(screen.getByRole('button', { name: /^edit/ })).toHaveAttribute(
      'aria-expanded',
      'true',
    );
    expect(screen.getByText(/@@ -18,3 \+18,3 @@/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /思考/ })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
  });

  it('never shows encrypted reasoning', () => {
    show(new RecordBuilder().reasoning('', 'gAAAA-secret').build());
    expect(document.body).not.toHaveTextContent('gAAAA');
    expect(screen.queryByRole('button', { name: /思考/ })).toBeNull();
  });

  it('shows other events as cards, distinct from owner messages', () => {
    show(
      new RecordBuilder()
        .runStarted()
        .event('timer.due', '提醒主人回邮件\n[schedule] 每日简报', 1)
        .text('好的')
        .runEnded()
        .runStarted()
        .event(
          'delegation.done',
          '[delegation call_1 worker completed]\n归档好了',
          2,
        )
        .build(),
    );
    const timer = screen.getByRole('region', { name: '日程「每日简报」' });
    expect(timer).toHaveTextContent('提醒主人回邮件');
    expect(timer).not.toHaveTextContent('[schedule]');
    expect(
      screen.getByRole('region', { name: 'worker 做完了' }),
    ).toHaveTextContent('归档好了');
  });

  it('builds event cards from meta.event when the shell gives it', () => {
    show(
      new RecordBuilder()
        .runStarted()
        // 文字里的事件头和正文都与 payload 不同：以 payload 为准。
        .event('timer.due', '[schedule] 文字里的名字\n文字里的正文', 1, {
          timer_id: 3,
          timer_kind: 'schedule',
          name: '早间简报',
          prompt: '看看今天的日程',
          previous: [],
        })
        .build(),
    );
    const card = screen.getByRole('region', { name: '日程「早间简报」' });
    expect(card).toHaveTextContent('看看今天的日程');
    expect(card).not.toHaveTextContent('文字里');
  });

  it('shows a failed run with its code and other endings as notes', () => {
    show(
      new RecordBuilder()
        .runStarted()
        .owner('hi', 1)
        .runEnded('failed', { code: 'C1003', message: 'rate limited' })
        .runStarted()
        .runEnded('cancelled')
        .runStarted()
        .runEnded('interrupted')
        .build(),
    );
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('模型服务限流');
    expect(alert).toHaveTextContent('C1003');
    expect(screen.getByText(/运行已取消/)).toBeInTheDocument();
    expect(screen.getByText(/运行被外壳重启打断/)).toBeInTheDocument();
  });

  it('expands failed bash output and marks interrupted calls', () => {
    show(
      new RecordBuilder()
        .runStarted()
        .calls(
          { id: 'b1', name: 'bash', args: { command: 'pytest' } },
          { id: 'b2', name: 'send_message', args: { text: '提醒' } },
        )
        .result('b1', 'failed', {
          exit_code: 1,
          stdout: '1 failed',
          stderr: 'boom',
        })
        .result(
          'b2',
          'Session interrupted; the tool call may or may not have run.',
          undefined,
          'failed',
        )
        .build(),
    );
    expect(screen.getByRole('button', { name: /^bash/ })).toHaveAttribute(
      'aria-expanded',
      'true',
    );
    expect(screen.getByText('boom')).toBeInTheDocument();
    expect(screen.getByText('被打断')).toBeInTheDocument();
  });

  it('shows the activity line while running and pending messages after the steps', () => {
    show(new RecordBuilder().runStarted().owner('第一句', 1).build(), {
      running: '1'.padStart(32, '0'),
      outgoing: [
        {
          clientId: 'c1',
          sessionId: 's-demo',
          text: '补充一句',
          attachments: [],
          status: 'queued',
          eventId: 2,
          error: null,
          createdAt: 0,
        },
      ],
    });
    expect(screen.getByText('补充一句')).toBeInTheDocument();
    expect(screen.getByText('已送达，等 Ello 读到')).toBeInTheDocument();
    expect(screen.getAllByText(/运行中/).length).toBeGreaterThan(0);
  });

  it('offers older records when there are more', () => {
    show(new RecordBuilder().text('后面的').build(), {
      patch: { hasMoreBefore: true, firstSeq: 300 },
    });
    expect(
      screen.getByRole('button', { name: '加载更早的记录' }),
    ).toBeInTheDocument();
  });

  it('says so when the session has no records yet', () => {
    show([]);
    expect(screen.getByText('这个会话还没有记录。')).toBeInTheDocument();
  });

  it('has no axe violations', async () => {
    const { container } = show(demoRecords());
    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations.map((violation) => violation.id)).toEqual([]);
  });
});
