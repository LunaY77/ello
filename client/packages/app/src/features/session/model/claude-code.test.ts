import { describe, expect, it } from 'vitest';

import { buildRawSteps, type RawStep } from './claude-code';

import type { RawEnvelope } from '@/lib/api';
import { CLAUDE_CODE_SAMPLE } from '@/testing/claude-code-sample';

const RUN = 'a'.repeat(32);

function envelopes(
  lines: readonly unknown[],
  run = RUN,
  from = 0,
): RawEnvelope[] {
  return lines.map((line, index) =>
    typeof line === 'string'
      ? { seq: from + index, at: '', run_id: run, format: 'text', text: line }
      : {
          seq: from + index,
          at: '',
          run_id: run,
          format: 'claude-code/stream-json',
          line: line as Record<string, unknown>,
        },
  );
}

const kinds = (steps: RawStep[]) => steps.map((step) => step.kind);

describe('buildRawSteps on a real Claude Code run', () => {
  const { steps, open } = buildRawSteps(envelopes(CLAUDE_CODE_SAMPLE));

  it('reads the init line, both tool rounds, the answer and the result', () => {
    expect(kinds(steps)).toEqual(['init', 'tools', 'tools', 'text', 'result']);
    expect(open).toEqual([]);
  });

  it('pairs every tool_use with its tool_result', () => {
    const calls = steps.flatMap((step) =>
      step.kind === 'tools' ? step.calls : [],
    );
    expect(calls.map((call) => [call.name, call.status])).toEqual([
      ['Read', 'ok'],
      ['Bash', 'ok'],
    ]);
    expect(calls[0]?.subject).toBe('/private/tmp/a3cc/source.txt');
    expect(calls[0]?.output).toContain('a3-sample-content');
    expect(calls[1]?.subject).toBe('ls');
    expect(calls[1]?.summary).toBe('4 行输出');
  });

  it('reads the final result without repeating the answer it just gave', () => {
    const result = steps.at(-1);
    expect(result).toMatchObject({ kind: 'result', ok: true, turns: 3 });
    expect(result?.kind === 'result' && result.text).toBe('');
    const answer = steps.at(-2);
    expect(answer?.kind === 'text' && answer.text).toContain(
      'a3-sample-content',
    );
  });

  it('keeps a result that says something new', () => {
    const { steps: other } = buildRawSteps(
      envelopes([
        {
          type: 'assistant',
          message: { content: [{ type: 'text', text: '看一下' }] },
        },
        { type: 'result', subtype: 'success', result: '已完成' },
      ]),
    );
    expect(other.at(-1)).toMatchObject({ kind: 'result', text: '已完成' });
  });
});

describe('buildRawSteps on unexpected input', () => {
  it('folds unknown types and text lines into one "other" step without crashing', () => {
    const { steps } = buildRawSteps(
      envelopes([
        { type: 'system', subtype: 'init', model: 'm' },
        { type: 'rate_limit_event', info: {} },
        'not json',
        { type: 'system', subtype: 'compact_boundary' },
        {
          type: 'assistant',
          message: { content: [{ type: 'text', text: '好' }] },
        },
      ]),
    );
    expect(kinds(steps)).toEqual(['init', 'other', 'text']);
    const other = steps[1];
    expect(
      other?.kind === 'other' && other.lines.map((line) => line.label),
    ).toEqual(['rate_limit_event', '文字', 'system/compact_boundary']);
  });

  it('survives malformed lines', () => {
    const { steps } = buildRawSteps(
      envelopes([
        { type: 'assistant' },
        { type: 'assistant', message: { content: 'plain' } },
        {
          type: 'assistant',
          message: { content: [null, 3, { type: 'tool_use' }] },
        },
        {
          type: 'user',
          message: { content: [{ type: 'tool_result', tool_use_id: 'nope' }] },
        },
        { type: 'result' },
        { type: 42 },
      ]),
    );
    expect(steps.length).toBeGreaterThan(0);
    // 没有 subtype 的 result 不算成功。
    expect(steps.find((step) => step.kind === 'result')).toMatchObject({
      ok: false,
    });
  });

  it('marks a tool call without a result as interrupted once its run ended', () => {
    const lines = envelopes([
      {
        type: 'assistant',
        message: {
          content: [
            {
              type: 'tool_use',
              id: 't1',
              name: 'Bash',
              input: { command: 'sleep 60' },
            },
          ],
        },
      },
    ]);
    expect(buildRawSteps(lines).open).toEqual(['t1']);
    const ended = buildRawSteps(lines, new Set([RUN]));
    expect(ended.open).toEqual([]);
    const step = ended.steps[0];
    expect(step?.kind === 'tools' && step.calls[0]?.status).toBe('interrupted');
  });

  it('marks failed tool results and failed runs', () => {
    const { steps } = buildRawSteps(
      envelopes([
        {
          type: 'assistant',
          message: {
            content: [
              {
                type: 'tool_use',
                id: 't',
                name: 'Read',
                input: { file_path: '/x' },
              },
            ],
          },
        },
        {
          type: 'user',
          message: {
            content: [
              {
                type: 'tool_result',
                tool_use_id: 't',
                is_error: true,
                content: [{ type: 'text', text: 'File does not exist.' }],
              },
            ],
          },
        },
        {
          type: 'result',
          subtype: 'error_max_turns',
          is_error: true,
          result: '',
        },
      ]),
    );
    const firstStep = steps[0];
    const call =
      firstStep?.kind === 'tools' ? (firstStep.calls[0] ?? null) : null;
    expect(call).toMatchObject({
      status: 'failed',
      summary: 'File does not exist.',
    });
    expect(steps[1]).toMatchObject({
      kind: 'result',
      ok: false,
      subtype: 'error_max_turns',
    });
  });

  it('pairs results across pages when lines arrive in two reads', () => {
    const all = envelopes(CLAUDE_CODE_SAMPLE);
    const first = buildRawSteps(all.slice(0, 2));
    expect(first.open).toHaveLength(1);
    const both = buildRawSteps(all);
    expect(both.open).toEqual([]);
  });
});
