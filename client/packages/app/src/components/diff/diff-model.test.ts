import { describe, expect, it, vi } from 'vitest';

import {
  apiHunksToSimpleHunks,
  buildFallbackHunkLines,
  buildFallbackSplitRows,
  computeDiffStats,
  computeGutterCh,
  countDiffRenderedLines,
  ELLO_PIERRE_UNSAFE_CSS,
  hunksToUnifiedPatch,
  LARGE_DIFF_VIRTUALIZE_THRESHOLD,
  MAX_DIFF_WORD_LENGTH,
  normalizePatchPath,
  parsePatchToSimpleHunks,
  safeParsePierreFileDiff,
  singleHunkToPatch,
  type SimpleDiffHunk,
} from './diff-model';

const SAMPLE_HUNK: SimpleDiffHunk = {
  old_start: 10,
  old_lines: 4,
  new_start: 10,
  new_lines: 5,
  header: '@@ -10,4 +10,5 @@ function refresh() {',
  lines: [
    ' const claims = decode(token);',
    '-if (claims.expired) throw new Error("old");',
    '+if (claims.expired) {',
    '+  throw new Error("expired");',
    '+}',
    ' return claims;',
  ],
};

describe('diff-model pure logic', () => {
  it('converts OpenAPI DiffHunk[] to SimpleDiffHunk[] and round-trips through unified patch', () => {
    const simple = apiHunksToSimpleHunks([
      {
        header: '@@ -42,2 +42,3 @@ class AgentCatalog:',
        old_start: 42,
        old_count: 2,
        new_start: 42,
        new_count: 3,
        lines: [
          { kind: 'ctx', old_line: 42, new_line: 42, text: 'def resolve():' },
          { kind: 'del', old_line: 43, new_line: null, text: '    return []' },
          {
            kind: 'add',
            old_line: null,
            new_line: 43,
            text: '    allow = True',
          },
          {
            kind: 'add',
            old_line: null,
            new_line: 44,
            text: '    return [allow]',
          },
        ],
      },
    ]);

    expect(simple).toHaveLength(1);
    expect(computeDiffStats(simple)).toEqual({ added: 2, removed: 1 });

    const patch = hunksToUnifiedPatch('python/ello/agents/__init__.py', simple);
    expect(patch).toContain('--- a/python/ello/agents/__init__.py');
    expect(patch).toContain('+++ b/python/ello/agents/__init__.py');
    expect(patch).toContain('@@ -42,2 +42,3 @@ class AgentCatalog:');

    const parsed = safeParsePierreFileDiff(patch, 'test-key');
    expect(parsed).not.toBeNull();
    expect(parsed?.name).toBe('python/ello/agents/__init__.py');
    expect(parsed?.hunks).toHaveLength(1);

    const reparsedSimple = parsePatchToSimpleHunks(patch);
    expect(reparsedSimple).toHaveLength(1);
    expect(reparsedSimple[0]?.old_start).toBe(42);
    expect(reparsedSimple[0]?.new_lines).toBe(3);
  });

  it('generates self-contained single-hunk patches and normalizes Windows/leading slash paths', () => {
    expect(normalizePatchPath('\\src\\auth\\session.ts')).toBe(
      'src/auth/session.ts',
    );
    expect(normalizePatchPath('')).toBe('untitled');

    const single = singleHunkToPatch('/src/auth/session.ts', SAMPLE_HUNK);
    expect(single).toContain(
      'diff --git a/src/auth/session.ts b/src/auth/session.ts',
    );
    expect(single).toContain('@@ -10,4 +10,5 @@ function refresh() {');
  });

  it('computes dynamic gutter width for 10k+ line numbers and virtualization thresholds', () => {
    expect(computeGutterCh([SAMPLE_HUNK])).toBe(3);
    expect(
      computeGutterCh([
        {
          old_start: 10240,
          old_lines: 3,
          new_start: 10240,
          new_lines: 4,
          lines: [' a', '-b', '+c', '+d'],
        },
      ]),
    ).toBe(5);

    const largeHunk: SimpleDiffHunk = {
      old_start: 1,
      old_lines: 200,
      new_start: 1,
      new_lines: 200,
      lines: Array.from({ length: 200 }, (_, i) => `+line_${i}`),
    };
    expect(countDiffRenderedLines([largeHunk])).toBeGreaterThan(
      LARGE_DIFF_VIRTUALIZE_THRESHOLD,
    );
  });

  it('handles empty and malformed patches safely with zero console.error', () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      expect(safeParsePierreFileDiff('')).toBeNull();
      expect(safeParsePierreFileDiff('   \n  ')).toBeNull();
      expect(safeParsePierreFileDiff('not a valid diff at all')).toBeNull();
      expect(errorSpy).not.toHaveBeenCalled();
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('guards super-long single lines from word-level diff stalls and pairs split rows cleanly', () => {
    const hugeDel = 'a'.repeat(MAX_DIFF_WORD_LENGTH + 50);
    const hugeAdd = 'b'.repeat(MAX_DIFF_WORD_LENGTH + 50);
    const lines = buildFallbackHunkLines({
      old_start: 1,
      old_lines: 2,
      new_start: 1,
      new_lines: 2,
      lines: [`-${hugeDel}`, `+${hugeAdd}`, ' const ok = true;'],
    });
    expect(lines).toHaveLength(3);
    expect(lines[0]?.segments).toEqual([{ text: hugeDel, changed: false }]);
    expect(lines[1]?.segments).toEqual([{ text: hugeAdd, changed: false }]);

    const splitRows = buildFallbackSplitRows(lines);
    expect(splitRows).toHaveLength(2);
    expect(splitRows[0]?.left?.kind).toBe('del');
    expect(splitRows[0]?.right?.kind).toBe('add');
    expect(splitRows[1]?.left?.kind).toBe('context');
    expect(splitRows[1]?.right?.kind).toBe('context');
  });

  it('binds Shadow DOM theme overrides exclusively to Ello CSS variables with zero color literals', () => {
    expect(ELLO_PIERRE_UNSAFE_CSS).toContain('var(--diff-add-bg)');
    expect(ELLO_PIERRE_UNSAFE_CSS).toContain('var(--diff-del-bg)');
    expect(ELLO_PIERRE_UNSAFE_CSS).toContain('var(--card)');
    expect(ELLO_PIERRE_UNSAFE_CSS).not.toMatch(/#[0-9a-f]{3,8}\b/i);
    expect(ELLO_PIERRE_UNSAFE_CSS).not.toMatch(/\b(?:rgb|rgba|hsl|oklch)\(/);
  });
});
