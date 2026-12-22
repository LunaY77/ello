import { describe, expect, it } from 'vitest';

import {
  formatCanonicalFileRef,
  mergeExternalChipsIntoApiSegments,
  normalizeApiFileSegments,
  parseFileLineRef,
} from './file-quote-segments';

describe('file-quote-segments', () => {
  it('parses single-line, short multi-line (#L1-3), canonical multi-line (#L1-L3), and plain paths', () => {
    expect(parseFileLineRef('README.md#L1-3')).toEqual({
      path: 'README.md',
      startLine: 1,
      endLine: 3,
    });
    expect(parseFileLineRef('src/app.ts#L10-L24')).toEqual({
      path: 'src/app.ts',
      startLine: 10,
      endLine: 24,
    });
    expect(parseFileLineRef('python/ello/agents/__init__.py#L14')).toEqual({
      path: 'python/ello/agents/__init__.py',
      startLine: 14,
      endLine: 14,
    });
    expect(parseFileLineRef('src/reversed.ts#L20-5')).toEqual({
      path: 'src/reversed.ts',
      startLine: 5,
      endLine: 20,
    });
    expect(parseFileLineRef('README.md')).toEqual({ path: 'README.md' });
  });

  it('formats canonical file refs with #L<start>-L<end> for ranges and #L<n> for single lines', () => {
    expect(
      formatCanonicalFileRef({ path: 'README.md', startLine: 1, endLine: 3 }),
    ).toBe('README.md#L1-L3');
    expect(
      formatCanonicalFileRef({ path: 'README.md', startLine: 14, endLine: 14 }),
    ).toBe('README.md#L14');
    expect(formatCanonicalFileRef({ path: 'README.md' })).toBe('README.md');
  });

  it('splits multi-line file quote chips into structured start_line/end_line and inserts whitespace separators before body text', () => {
    const result = mergeExternalChipsIntoApiSegments(
      [
        {
          id: 'file:README.md#L1-3',
          type: 'file',
          label: '@README.md#L1-3',
        },
        {
          id: 'file:src/main.ts#L42',
          type: 'file',
          label: '@main.ts#L42',
        },
      ],
      '请检查这两段逻辑',
      [{ type: 'text', text: '请检查这两段逻辑' }],
    );

    expect(result.chipTextRefs).toEqual([
      '@README.md#L1-L3',
      '@src/main.ts#L42',
    ]);
    expect(result.apiSegments).toEqual([
      { type: 'file', path: 'README.md', start_line: 1, end_line: 3 },
      { type: 'text', text: ' ' },
      { type: 'file', path: 'src/main.ts', start_line: 42, end_line: 42 },
      { type: 'text', text: '\n\n' },
      { type: 'text', text: '请检查这两段逻辑' },
    ]);
  });

  it('emits structured file segment without trailing separator when editor body is empty', () => {
    const result = mergeExternalChipsIntoApiSegments(
      [
        {
          id: 'file:README.md#L1-3',
          type: 'file',
          label: '@README.md#L1-3',
        },
      ],
      '',
      [],
    );

    expect(result.apiSegments).toEqual([
      { type: 'file', path: 'README.md', start_line: 1, end_line: 3 },
    ]);
  });

  it('normalizes legacy file segments carrying #L ranges inside path', () => {
    expect(
      normalizeApiFileSegments([
        { type: 'file', path: 'docs/spec.md#L7-12' },
        { type: 'text', text: ' 看看这段' },
      ]),
    ).toEqual([
      { type: 'file', path: 'docs/spec.md', start_line: 7, end_line: 12 },
      { type: 'text', text: ' 看看这段' },
    ]);
  });
});
