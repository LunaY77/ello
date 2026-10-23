import { commandIds, messageKeys } from '@ello/client';
import { describe, expect, it } from 'vitest';

import { COMMAND_LABELS, messageText } from './labels';

describe('labels', () => {
  it('covers every shared command and message key', () => {
    for (const id of commandIds)
      expect(COMMAND_LABELS[id]?.title, id).toBeTruthy();
    for (const key of messageKeys)
      expect(messageText({ key }), key).not.toBe(key);
  });

  it('formats byte counts', () => {
    expect(
      messageText({
        key: 'export.done',
        params: { location: 'a.md', bytes: 2048 },
      }),
    ).toBe('已导出到 a.md（2.0 kB）');
  });
});
