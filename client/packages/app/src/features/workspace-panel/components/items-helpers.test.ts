import { describe, expect, it } from 'vitest';

import { formatWorkItemNum } from './items-helpers';

describe('items-helpers formatWorkItemNum', () => {
  it('never renders fake #0 even for non-ULID trailing zero IDs', () => {
    expect(formatWorkItemNum('witem_sub_0')).not.toBe('#0');
    expect(formatWorkItemNum('witem_000')).not.toBe('#0');
    expect(formatWorkItemNum('01J00000000000000000000000')).toBe('#0000');
  });
});
