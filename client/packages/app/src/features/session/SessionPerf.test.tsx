import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { MarkdownBoundary } from './components/transcript/Markdown';
import { Transcript } from './components/transcript/Transcript';
import { buildRawSteps } from './model/claude-code';
import { hunkLines, MAX_WORD_DIFF_LENGTH } from './model/diff';
import { buildSteps } from './model/steps';
import { toolView, type ToolCall } from './model/tool-view';
import type { TranscriptState } from './model/use-transcript';

import type { RawEnvelope } from '@/lib/api';
import { RecordBuilder } from '@/testing/record-builder';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('incremental buildSteps & buildRawSteps', () => {
  it('preserves object identity of untouched earlier steps when appending records', () => {
    const base = new RecordBuilder()
      .runStarted()
      .owner('第一句', 1)
      .text('第一段回答')
      .runEnded()
      .build();
    const first = buildSteps(base);

    const extended = [
      ...base,
      ...new RecordBuilder()
        .runStarted()
        .owner('第二句', 2)
        .text('第二段回答')
        .build(),
    ];
    // Adjust seq so they are strictly increasing
    const normalized = extended.map((rec, idx) => ({ ...rec, seq: idx + 1 }));
    // Keep original references for prefix
    const prefixAndNew = [...base, ...normalized.slice(base.length)];
    const second = buildSteps(prefixAndNew);

    expect(second.steps.length).toBeGreaterThan(first.steps.length);
    for (let i = 0; i < first.steps.length; i++) {
      expect(second.steps[i]).toBe(first.steps[i]);
    }
  });

  it('clones pending delegation.cancel step when its output arrives incrementally', () => {
    const builder = new RecordBuilder()
      .runStarted()
      .owner('停止排队任务', 1)
      .call('c1', 'delegate', { action: 'cancel', session_id: 'child-1' });
    const firstRecords = builder.build();
    const first = buildSteps(firstRecords);

    builder.result(
      'c1',
      JSON.stringify({
        cancelled: true,
        was: 'queued',
        session_id: 'child-1',
      }),
    );
    const secondRecords = builder.build();
    // Preserve prefix references as live SSE append does
    const combined = [
      ...firstRecords,
      ...secondRecords.slice(firstRecords.length),
    ];
    const second = buildSteps(combined);

    const firstCancel = first.steps.find((s) => s.kind === 'delegation.cancel');
    const secondCancel = second.steps.find(
      (s) => s.kind === 'delegation.cancel',
    );
    expect(firstCancel).toBeDefined();
    expect(secondCancel).toBeDefined();
    expect(secondCancel).not.toBe(firstCancel);
    if (secondCancel?.kind === 'delegation.cancel') {
      expect(secondCancel.was).toBe('queued');
      expect(secondCancel.withdrawn).toBe(true);
    }
  });

  it('incrementally builds raw steps and defers JSON.stringify until expanded', () => {
    let stringified = false;
    const inputObj = {
      file_path: '/tmp/a.txt',
      toJSON() {
        stringified = true;
        return { file_path: '/tmp/a.txt' };
      },
    };
    const lines: RawEnvelope[] = [
      {
        seq: 1,
        at: '',
        run_id: 'r1',
        format: 'claude-code/stream-json',
        line: { type: 'system', subtype: 'init', model: 'claude' },
      },
      {
        seq: 2,
        at: '',
        run_id: 'r1',
        format: 'claude-code/stream-json',
        line: {
          type: 'assistant',
          message: {
            content: [
              {
                type: 'tool_use',
                id: 't1',
                name: 'Read',
                input: inputObj,
              },
            ],
          },
        },
      },
    ];
    const first = buildRawSteps(lines);
    // 尚未展开读取 call.input 时不应触发 JSON.stringify。
    expect(stringified).toBe(false);

    const appended: RawEnvelope[] = [
      ...lines,
      {
        seq: 3,
        at: '',
        run_id: 'r1',
        format: 'claude-code/stream-json',
        line: {
          type: 'assistant',
          message: { content: [{ type: 'text', text: '完成了' }] },
        },
      },
    ];
    const second = buildRawSteps(appended);
    expect(second.steps[0]).toBe(first.steps[0]);
    expect(second.steps[1]).toBe(first.steps[1]);

    // 展开时访问 call.input 才触发序列化。
    const toolStep = second.steps[1];
    expect(toolStep?.kind).toBe('tools');
    if (toolStep?.kind === 'tools') {
      expect(toolStep.calls[0]?.input).toContain('/tmp/a.txt');
      expect(stringified).toBe(true);
    }
  });
});

describe('diffWords circuit breaker', () => {
  it('skips word-level diff when line length exceeds MAX_WORD_DIFF_LENGTH', () => {
    const longA = 'a'.repeat(MAX_WORD_DIFF_LENGTH + 1);
    const longB = 'b'.repeat(MAX_WORD_DIFF_LENGTH + 1);
    const lines = hunkLines({
      old_start: 1,
      old_lines: 1,
      new_start: 1,
      new_lines: 1,
      lines: [`-${longA}`, `+${longB}`],
    });
    expect(lines).toHaveLength(2);
    expect(lines[0]?.segments).toEqual([{ text: longA, changed: false }]);
    expect(lines[1]?.segments).toEqual([{ text: longB, changed: false }]);
  });

  it('computes word-level diff for normal length lines', () => {
    const lines = hunkLines({
      old_start: 1,
      old_lines: 1,
      new_start: 1,
      new_lines: 1,
      lines: ['-hello world', '+hello ello'],
    });
    expect(lines[0]?.segments.some((s) => s.changed)).toBe(true);
    expect(lines[1]?.segments.some((s) => s.changed)).toBe(true);
  });
});

describe('MarkdownBoundary', () => {
  it('resets failed state when text prop changes', () => {
    const consoleError = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);
    function Flaky({ text }: { text: string }) {
      if (text === 'bad') throw new Error('boom');
      return <span>{text}</span>;
    }

    const { rerender } = render(
      <MarkdownBoundary text="bad">
        <Flaky text="bad" />
      </MarkdownBoundary>,
    );
    expect(screen.getByText('bad').tagName).toBe('PRE');

    rerender(
      <MarkdownBoundary text="good">
        <Flaky text="good" />
      </MarkdownBoundary>,
    );
    expect(screen.getByText('good').tagName).toBe('SPAN');
    consoleError.mockRestore();
  });
});

describe('toolView Zod validation', () => {
  it('falls back to generic view when edit patch hunks are malformed', () => {
    const call: ToolCall = {
      callId: 'c1',
      name: 'edit',
      arguments: JSON.stringify({ file_path: 'a.ts' }),
      output: 'ok',
      outcome: 'success',
      metadata: {
        path: 'a.ts',
        patch: [{ old_start: 1, lines: [123] }],
      },
    };
    const view = toolView(call);
    expect(view.builtin).toBeNull();
    expect(view.status).toBe('ok');
  });

  it('accepts valid edit patch hunks', () => {
    const call: ToolCall = {
      callId: 'c2',
      name: 'edit',
      arguments: JSON.stringify({ file_path: 'a.ts' }),
      output: 'ok',
      outcome: 'success',
      metadata: {
        path: 'a.ts',
        patch: [
          {
            old_start: 1,
            old_lines: 1,
            new_start: 1,
            new_lines: 1,
            lines: ['-a', '+b'],
          },
        ],
      },
    };
    const view = toolView(call);
    expect(view.builtin?.name).toBe('edit');
  });
});

describe('Transcript olderError & virtualization', () => {
  it('shows olderError with retry button and stops auto-prepend', () => {
    const loadOlder = vi.fn(() => Promise.resolve());
    const records = new RecordBuilder().text('最新消息').build();
    const transcript: TranscriptState = {
      status: 'ready',
      records,
      firstSeq: records[0]?.seq ?? null,
      lastSeq: records.at(-1)?.seq ?? null,
      hasMoreBefore: true,
      loadingOlder: false,
      olderError: { text: '网络超时', code: 'E_NET', detail: null },
      error: null,
      loadOlder,
      reload: () => undefined,
    };
    renderWithProviders(
      <Transcript
        sessionId="s-err"
        transcript={transcript}
        outgoing={[]}
        runningRunId={null}
      />,
    );
    expect(
      screen.getByText(/加载更早的记录失败：网络超时/),
    ).toBeInTheDocument();
    expect(loadOlder).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(loadOlder).toHaveBeenCalledTimes(1);
  });
});
