import { describe, expect, it } from 'vitest';

import {
  formatToolArguments,
  outputText,
  toolView,
  type ToolCall,
} from './tool-view';

describe('outputText', () => {
  it('handles strings, null, undefined, and primitive values safely', () => {
    expect(outputText(null)).toBe('');
    expect(outputText(undefined)).toBe('');
    expect(outputText('plain output')).toBe('plain output');
    expect(outputText(0)).toBe('0');
    expect(outputText(42)).toBe('42');
    expect(outputText(true)).toBe('true');
    expect(outputText(false)).toBe('false');
    expect(outputText(9007199254740993n)).toBe('9007199254740993');
  });

  it('extracts text and image placeholders from InputContent and mixed arrays', () => {
    expect(
      outputText([
        { type: 'input_text', text: '第一行' },
        { type: 'input_image', image_url: 'data:image/png;base64,AAA' },
        { type: 'input_text', text: '第二行' },
      ]),
    ).toBe('第一行\n[图片]\n第二行');

    expect(outputText(['raw', 123, { text: 'nested' }, null])).toBe(
      'raw\n123\nnested\n',
    );
  });

  it('extracts readable text from object outputs like { exit_code, output } without throwing', () => {
    expect(outputText({ exit_code: 0, output: '任务已启动' })).toBe(
      '任务已启动',
    );
    expect(outputText({ exit_code: 2, output: '参数无效' })).toBe(
      '参数无效\n(exit_code: 2)',
    );
    expect(outputText({ exit_code: 0, output: '' })).toBe('exit_code: 0');
    expect(
      outputText({ stdout: 'ok line', stderr: 'warn line', exit_code: 1 }),
    ).toBe('ok line\nstderr:\nwarn line\n(exit_code: 1)');
    expect(outputText({ text: '来自 text 字段' })).toBe('来自 text 字段');
    expect(outputText({ content: '来自 content 字段' })).toBe(
      '来自 content 字段',
    );
    expect(outputText({ message: '来自 message 字段' })).toBe(
      '来自 message 字段',
    );
    expect(outputText({ output: { text: '嵌套文本' } })).toBe('嵌套文本');
  });

  it('falls back to safe JSON formatting for arbitrary objects and circular references', () => {
    expect(outputText({ status: 'ok', count: 3 })).toBe(
      '{\n  "status": "ok",\n  "count": 3\n}',
    );

    const circular: Record<string, unknown> = { status: 'loop' };
    circular.self = circular;
    const formatted = outputText(circular);
    expect(formatted).toContain('"status": "loop"');
    expect(formatted).toContain('[Circular]');

    const selfOutput: Record<string, unknown> = {};
    selfOutput.output = selfOutput;
    expect(outputText(selfOutput)).toBe('[Circular]');
  });
});

describe('formatToolArguments and toolView safety', () => {
  it('formats string, object, truncated, and circular arguments safely', () => {
    expect(formatToolArguments('')).toBe('{}');
    expect(formatToolArguments(null)).toBe('{}');
    expect(formatToolArguments('{"a":1}')).toBe('{\n  "a": 1\n}');
    expect(formatToolArguments('{"truncated":')).toBe('{"truncated":');
    expect(formatToolArguments({ action: 'list' })).toBe(
      '{\n  "action": "list"\n}',
    );

    const circular: Record<string, unknown> = { key: 'val' };
    circular.self = circular;
    expect(formatToolArguments(circular)).toContain('[Circular]');
  });

  it('builds toolView safely for non-builtin tools with object outputs', () => {
    const call: ToolCall = {
      callId: 'call_manage_1',
      name: 'manage_task',
      arguments: JSON.stringify({ action: 'status', task_id: 't1' }),
      output: { exit_code: 0, output: 'task t1 is running' },
      outcome: 'success',
      metadata: undefined,
    };
    const view = toolView(call);
    expect(view.status).toBe('ok');
    expect(view.builtin).toBeNull();
    expect(view.title).toBe('manage_task');

    const failedCall: ToolCall = {
      ...call,
      callId: 'call_manage_2',
      outcome: 'failed',
      output: { exit_code: 1, output: 'task not found\ndetail' },
    };
    const failedView = toolView(failedCall);
    expect(failedView.status).toBe('failed');
    expect(failedView.summary).toBe('task not found');

    const malformedCall = {
      callId: 'call_weird',
      name: null,
      arguments: { raw: true },
      output: { exit_code: 0, output: 'safe' },
      outcome: 'retry',
      metadata: undefined,
    } as unknown as ToolCall;
    expect(toolView(malformedCall)).toMatchObject({
      status: 'retry',
      title: '工具结果',
      summary: 'safe',
    });
  });
});
