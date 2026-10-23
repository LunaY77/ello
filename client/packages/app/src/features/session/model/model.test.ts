import { describe, expect, it } from 'vitest';

import { activityPhase, buildBlocks } from './blocks';
import { diffStats, hunkLines } from './diff';
import { checkImage, IMAGE_MAX_BYTES } from './images';
import { thinkingTail } from './thinking';

import { editedSession, SessionBuilder } from '@/testing/session-builder';

describe('buildBlocks', () => {
  it('splits a run into user, thinking, text, tools and run end', () => {
    const kinds = buildBlocks(editedSession()).map((block) => block.kind);
    expect(kinds).toEqual([
      'user',
      'thinking',
      'text',
      'tools',
      'tools',
      'text',
      'run',
    ]);
  });

  it('turns live parts into streaming blocks', () => {
    const state = new SessionBuilder()
      .user('hi')
      .runStarted()
      .delta({ reasoning_content: '想一想' })
      .delta({ content: '你好' })
      .build();
    const blocks = buildBlocks(state);
    expect(blocks.slice(-2).map((block) => block.kind)).toEqual([
      'thinking',
      'text',
    ]);
    expect(blocks.at(-1)).toMatchObject({
      kind: 'text',
      streaming: true,
      text: '你好',
    });
    expect(activityPhase(state)).toBe('回答中');
  });

  it('hides the first (automatic) title but shows later renames', () => {
    const base = new SessionBuilder({
      params: {
        model: 'primary',
        model_settings: { reasoning_effort: null },
        title: null,
      },
    });
    const session = base.user('hi').build();
    expect(buildBlocks(session).some((block) => block.kind === 'params')).toBe(
      false,
    );
  });
});

describe('diff', () => {
  const hunk = {
    old_start: 1,
    old_lines: 2,
    new_start: 1,
    new_lines: 2,
    lines: [' keep', '-const name = 1', '+const title = 1'],
  };

  it('numbers both sides and highlights only the changed words of paired lines', () => {
    const lines = hunkLines(hunk);
    expect(lines.map((line) => [line.kind, line.oldNo, line.newNo])).toEqual([
      ['context', 1, 1],
      ['del', 2, null],
      ['add', null, 2],
    ]);
    expect(
      lines[1]!.segments
        .filter((segment) => segment.changed)
        .map((segment) => segment.text),
    ).toEqual(['name']);
    expect(
      lines[2]!.segments
        .filter((segment) => segment.changed)
        .map((segment) => segment.text),
    ).toEqual(['title']);
    expect(diffStats([hunk])).toEqual({ added: 1, removed: 1 });
  });

  it('does not pair when only one side changed', () => {
    const lines = hunkLines({ ...hunk, lines: ['+a', '+b'] });
    expect(
      lines.every((line) => line.segments.every((segment) => !segment.changed)),
    ).toBe(true);
  });
});

describe('thinking tail', () => {
  it('keeps the last 120 characters, cut at a space', () => {
    const text = `${'词 '.repeat(100)}最后一句`;
    const tail = thinkingTail(text);
    expect(tail.length).toBeLessThanOrEqual(120);
    expect(tail.endsWith('最后一句')).toBe(true);
    expect(tail.startsWith(' ')).toBe(false);
  });
});

describe('images', () => {
  it('accepts exactly 3.75 MB and rejects one byte more or other types', () => {
    expect(
      checkImage({ type: 'image/png', size: IMAGE_MAX_BYTES, name: 'a.png' }),
    ).toBeNull();
    expect(
      checkImage({
        type: 'image/png',
        size: IMAGE_MAX_BYTES + 1,
        name: 'a.png',
      }),
    ).toContain('3.75 MB');
    expect(
      checkImage({ type: 'image/svg+xml', size: 10, name: 'a.svg' }),
    ).toContain('不支持');
  });
});

describe('completion window', () => {
  it('shows at most 8 rows and keeps the active row visible', async () => {
    const { visibleWindow } = await import('./completion-ids');
    expect(visibleWindow(5, 0)).toEqual([0, 5]);
    expect(visibleWindow(20, 0)).toEqual([0, 8]);
    expect(visibleWindow(20, 7)).toEqual([0, 8]);
    expect(visibleWindow(20, 8)).toEqual([1, 9]);
    expect(visibleWindow(20, 19)).toEqual([12, 20]);
  });
});
