import { describe, expect, it } from 'vitest';

import { visibleDrafts } from './drafts';

import type { StreamBuffer as Draft } from '@/store/stream-buffer';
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
    expect(shown[0]?.id).toBe(mixed.id);
    expect(shown[0]?.items).toEqual([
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

  it("keeps the new draft when the previous request's record arrives late and both outputs start the same", () => {
    // 同一次运行里相邻两次请求的输出开头相同：第一份草稿已 end，第二份正在输出。
    const first = draft({ id: 1, ended: true, baseline: 1 });
    const second = draft({
      id: 2,
      baseline: 1,
      items: [{ kind: 'text', itemIndex: 0, text: '整理好了' }],
    });
    // 只有第一次请求的记录到了：只认领给第一份，第二份保留。
    const late = base().text('整理好了，先看邮件。').build();
    const shown = visibleDrafts([first, second], late);
    expect(shown.map((entry) => entry.id)).toEqual([2]);
    // 第二次请求的记录也到了：两份都不再显示。
    const both = base()
      .text('整理好了，先看邮件。')
      .text('整理好了，邮件看完了。')
      .build();
    expect(visibleDrafts([first, second], both)).toEqual([]);
    // 第一份已经去掉时，开头相同的记录无法和第二份区分，仍然按开头匹配。
    expect(visibleDrafts([second], late)).toEqual([]);
  });
});
