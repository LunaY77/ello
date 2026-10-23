import stringWidth from 'string-width';
import { describe, expect, it } from 'vitest';

import { allocateLive, composerMaxRows, layoutFrame } from './layout';

import { SPINNER_FRAMES } from '@/lib/theme/glyphs';

const sections = (over: Partial<Parameters<typeof allocateLive>[1]> = {}) => ({
  thinking: null,
  tail: [],
  tools: [],
  compacting: null,
  queue: [],
  queueTitle: 'Queued',
  moreTools: (n: number) => `+${n} running`,
  moreQueued: (n: number) => `+${n} queued`,
  ...over,
});

describe('frame layout', () => {
  it('the dynamic frame always fits in rows - 1 when fits is true', () => {
    for (let rows = 4; rows <= 60; rows++) {
      for (const panel of [0, 3, 8]) {
        for (const suggestions of [0, 6]) {
          const composer = composerMaxRows(rows);
          const layout = layoutFrame({
            rows,
            panelRows: panel,
            suggestionRows: suggestions,
            composerRows: composer,
            agentListRows: 0,
          });
          if (layout.fits)
            expect(layout.dockRows + layout.liveRows).toBeLessThanOrEqual(
              rows - 1,
            );
          else expect(layout.liveRows).toBe(0);
        }
      }
    }
  });

  it('allocates thinking, tail, cards and queue within the budget and folds the rest', () => {
    const tools = Array.from({ length: 10 }, (_, i) => [`card ${i}`, 'body']);
    const queue = ['a', 'b', 'c', 'd', 'e'];
    const tail = Array.from({ length: 30 }, (_, i) => `line ${i}`);
    for (const rows of [0, 1, 3, 8, 12, 20, 40]) {
      const lines = allocateLive(
        rows,
        sections({ thinking: 'thinking', tail, tools, queue }),
      );
      expect(lines.length).toBeLessThanOrEqual(rows);
    }
    const lines = allocateLive(
      20,
      sections({ thinking: 'thinking', tail, tools, queue }),
    );
    expect(lines[0]).toBe('thinking');
    expect(lines).toContain('+2 queued');
    expect(lines.some((line) => /^\+\d+ running$/.test(line))).toBe(true);
    expect(lines.at(-1)).toBe('+2 queued');
  });

  it('spinner frames are all one column wide', () => {
    for (const frame of SPINNER_FRAMES) expect(stringWidth(frame)).toBe(1);
  });
});
