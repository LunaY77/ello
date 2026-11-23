import { describe, expect, it } from 'vitest';

import { visibleDrafts } from './drafts';

import type { Draft } from '@/store/shell';
import { RecordBuilder } from '@/testing/record-builder';

const RUN = '1'.padStart(32, '0');

function draft(patch: Partial<Draft> = {}): Draft {
  return {
    id: 1,
    runId: RUN,
    items: [{ kind: 'text', itemIndex: 0, text: '整理好了' }],
    ended: false,
    baseline: 1,
    ...patch,
  };
}

describe('visibleDrafts', () => {
  const base = () => new RecordBuilder().runStarted();

  it('hides a draft whose text is already in a newer record of the same run', () => {
    const records = base().text('整理好了，一共三项。').build();
    expect(visibleDrafts([draft()], records)).toEqual([]);
    const reasoning = draft({
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '先看\n看' },
        { kind: 'text', itemIndex: 0, text: '整理好了' },
      ],
    });
    const both = base().reasoning('先看 看。').text('整理好了。').build();
    expect(visibleDrafts([reasoning], both)).toEqual([]);
  });

  it('keeps the draft when the record is older, of another run or a different text', () => {
    const shown = [draft()];
    // 草稿开始之前就加载了的记录（上一次模型请求）不算。
    const older = base().text('整理好了').build();
    expect(visibleDrafts([draft({ baseline: 2 })], older)).toHaveLength(1);
    // 还没读到记录时不知道从哪里算起。
    expect(visibleDrafts([draft({ baseline: null })], older)).toHaveLength(1);
    // 别的运行。
    expect(visibleDrafts([draft({ runId: 'other' })], older)).toHaveLength(1);
    // 文字接不上（新的一次请求）。
    expect(visibleDrafts(shown, base().text('另一段').build())).toBe(shown);
  });

  it('replaces the draft part by part: reasoning already in the record is not shown twice', () => {
    const mixed = draft({
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '想' },
        { kind: 'text', itemIndex: 0, text: '答' },
      ],
    });
    // 先读到推理的记录：草稿只剩正文，id 不变（不重新挂载）。
    const shown = visibleDrafts([mixed], base().reasoning('想').build());
    expect(shown).toHaveLength(1);
    expect(shown[0]!.id).toBe(mixed.id);
    expect(shown[0]!.items).toEqual([
      { kind: 'text', itemIndex: 0, text: '答' },
    ]);
    // 正文也到了：整份不显示。
    expect(
      visibleDrafts([mixed], base().reasoning('想').text('答').build()),
    ).toEqual([]);
    // 别的运行的推理不算。
    const other = base().runEnded().runStarted().reasoning('想').build();
    expect(visibleDrafts([mixed], other)).toEqual([mixed]);
  });
});
