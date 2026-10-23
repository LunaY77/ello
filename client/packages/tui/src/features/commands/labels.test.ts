import { commandIds, messageKeys } from '@ello/client';
import { expect, it } from 'vitest';

import { createRegistry } from './command-host';
import { COMMAND_LABELS, messageText } from './labels';

it('every command id and message key has English text', () => {
  for (const id of [
    ...commandIds,
    ...createRegistry()
      .list()
      .map((spec) => spec.id),
  ]) {
    expect(COMMAND_LABELS[id]?.title, id).toBeTruthy();
    expect(COMMAND_LABELS[id]?.description, id).toBeTruthy();
  }
  for (const key of messageKeys)
    expect(messageText({ key }), key).not.toBe(key);
  expect(
    messageText({
      key: 'export.done',
      params: { location: 'a.md', bytes: 12_300 },
    }),
  ).toBe('Exported to a.md (12.3 kB)');
});

it('registers the commands in the documented order', () => {
  expect(
    createRegistry()
      .list()
      .map((spec) => spec.slash),
  ).toEqual([
    'new',
    'resume',
    'model',
    'effort',
    'compact',
    'rewind',
    'fork',
    'export',
    'rename',
    'delete',
    'help',
    'theme',
    'quit',
  ]);
});
