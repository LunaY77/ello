import { fireEvent, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import type { SimpleDiffHunk } from './diff-model';
import { PierreDiffViewer } from './PierreDiffViewer';

import { renderWithProviders } from '@/testing/RenderWithProviders';

const SAMPLE_HUNKS: SimpleDiffHunk[] = [
  {
    old_start: 10,
    old_lines: 3,
    new_start: 10,
    new_lines: 4,
    header: '@@ -10,3 +10,4 @@ export function validate() {',
    lines: [
      ' const ok = check(input);',
      '-return ok;',
      '+if (!ok) throw new Error("invalid");',
      '+return true;',
      ' }',
    ],
  },
];

describe('PierreDiffViewer', () => {
  it('toggles between Unified and Split views cleanly in fallback jsdom environment with zero console.error', async () => {
    const user = userEvent.setup();
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      renderWithProviders(
        <PierreDiffViewer path="src/auth/validate.ts" hunks={SAMPLE_HUNKS} />,
      );

      const viewer = screen.getByTestId('diff-view');
      expect(viewer).toHaveAttribute('data-diff-engine', 'fallback');
      expect(viewer).toHaveAttribute('data-diff-style', 'unified');
      expect(viewer).toHaveAttribute('data-gutter-ch', '3');

      const splitBtn = screen.getByTestId('diff-mode-split');
      await user.click(splitBtn);
      expect(viewer).toHaveAttribute('data-diff-style', 'split');
      expect(splitBtn).toHaveAttribute('aria-pressed', 'true');
      expect(
        viewer.querySelectorAll('[data-diff-split-row="true"]').length,
      ).toBeGreaterThan(0);

      const unifiedBtn = screen.getByTestId('diff-mode-unified');
      await user.click(unifiedBtn);
      expect(viewer).toHaveAttribute('data-diff-style', 'unified');
      expect(errorSpy).not.toHaveBeenCalled();
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('handles empty diff, binary diff, 1,200-line virtualized flag, and super-long single lines safely', () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      const emptyView = renderWithProviders(
        <PierreDiffViewer path="src/empty.ts" hunks={[]} />,
      );
      expect(screen.getByTestId('diff-empty-placeholder')).toBeInTheDocument();
      emptyView.unmount();

      const binaryView = renderWithProviders(
        <PierreDiffViewer path="assets/logo.png" hunks={[]} isBinary />,
      );
      expect(screen.getByTestId('diff-binary-placeholder')).toBeInTheDocument();
      binaryView.unmount();

      const largeHunk: SimpleDiffHunk = {
        old_start: 1,
        old_lines: 600,
        new_start: 1,
        new_lines: 600,
        lines: [
          `-${'x'.repeat(2500)}`,
          `+${'y'.repeat(2500)}`,
          ...Array.from({ length: 1198 }, (_, i) => `+const row_${i} = ${i};`),
        ],
      };
      const largeView = renderWithProviders(
        <PierreDiffViewer path="src/large.ts" hunks={[largeHunk]} />,
      );
      expect(screen.getByTestId('diff-view')).toHaveAttribute(
        'data-diff-virtualized',
        'true',
      );
      largeView.unmount();
      expect(errorSpy).not.toHaveBeenCalled();
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('fires hunk-level stage/unstage/discard callbacks with valid unified patch and renders inline annotations', async () => {
    const user = userEvent.setup();
    const onStageHunk = vi.fn();
    const onUnstageHunk = vi.fn();
    const onDiscardHunk = vi.fn();
    const onLineSelected = vi.fn();

    renderWithProviders(
      <PierreDiffViewer
        path="src/auth/validate.ts"
        hunks={SAMPLE_HUNKS}
        enableLineSelection
        onLineSelected={onLineSelected}
        renderFallbackAnnotation={(lineNumber, side) =>
          side === 'additions' && lineNumber === 11 ? (
            <div data-testid="inline-test-annotation">Review note on L11</div>
          ) : null
        }
        hunkActions={{
          mode: 'mixed',
          onStageHunk,
          onUnstageHunk,
          onDiscardHunk,
        }}
      />,
    );

    expect(screen.getByTestId('inline-test-annotation')).toHaveTextContent(
      'Review note on L11',
    );

    await user.click(screen.getByRole('button', { name: '暂存变更块 #1' }));
    expect(onStageHunk).toHaveBeenCalledTimes(1);
    expect(onStageHunk.mock.calls[0]?.[0]).toBe(0);
    expect(String(onStageHunk.mock.calls[0]?.[1])).toContain(
      '+++ b/src/auth/validate.ts',
    );

    await user.click(screen.getByRole('button', { name: '取消暂存变更块 #1' }));
    expect(onUnstageHunk).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole('button', { name: '丢弃变更块 #1' }));
    expect(onDiscardHunk).toHaveBeenCalledTimes(1);

    const addRow = screen
      .getByTestId('diff-view')
      .querySelector<HTMLElement>('tr[data-diff-line="add"]');
    if (!addRow) throw new Error('missing add row');
    fireEvent.click(addRow);
    expect(onLineSelected).toHaveBeenCalledWith({
      start: 11,
      end: 11,
      side: 'additions',
    });
  });
});
