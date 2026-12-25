import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  resolveSlottedPierreHunkIndices,
  type SimpleDiffHunk,
} from './diff-model';
import { DiffRenderErrorBoundary, PierreDiffViewer } from './PierreDiffViewer';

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
    // Floating HunkActionStrip is removed; actions live inline on the right of each @@ hunk header row
    expect(screen.queryByTestId('diff-hunk-actions')).toBeNull();
    const hunkHeaderRow = screen
      .getByTestId('diff-view')
      .querySelector<HTMLElement>(
        'tr[data-hunk-header="true"][data-hunk-index="0"]',
      );
    if (!hunkHeaderRow) throw new Error('missing inline hunk header row');
    expect(
      hunkHeaderRow.querySelector('[data-testid="diff-hunk-row-actions-0"]'),
    ).not.toBeNull();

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

  it('refreshes immediately when switching between equal-length, equal-stat diffs on the same path', () => {
    const hunksA: SimpleDiffHunk[] = [
      {
        old_start: 1,
        old_lines: 1,
        new_start: 1,
        new_lines: 1,
        lines: ['-const port = 8080;', '+const port = 9090;'],
      },
    ];
    const hunksB: SimpleDiffHunk[] = [
      {
        old_start: 1,
        old_lines: 1,
        new_start: 1,
        new_lines: 1,
        lines: ['-const host = 1111;', '+const host = 2222;'],
      },
    ];

    const { rerender } = render(
      <PierreDiffViewer path="src/config.ts" hunks={hunksA} />,
    );
    expect(screen.getByTestId('diff-view').textContent).toContain('9090');

    rerender(<PierreDiffViewer path="src/config.ts" hunks={hunksB} />);
    const updatedText = screen.getByTestId('diff-view').textContent;
    expect(updatedText).toContain('2222');
    expect(updatedText).not.toContain('9090');
  });

  it('hides Split button and forces unified style when allowSplit is false', () => {
    renderWithProviders(
      <PierreDiffViewer
        path="src/narrow.ts"
        hunks={SAMPLE_HUNKS}
        defaultDiffStyle="split"
        allowSplit={false}
      />,
    );

    const viewer = screen.getByTestId('diff-view');
    expect(viewer).toHaveAttribute('data-diff-style', 'unified');
    expect(screen.queryByTestId('diff-mode-split')).toBeNull();
    expect(screen.getByTestId('diff-mode-unified')).toBeInTheDocument();
  });

  it('resolves slotted Pierre hunk indices skipping collapsedBefore=0 and trailing EOF slots', () => {
    expect(
      resolveSlottedPierreHunkIndices(
        [
          { collapsedBefore: 0 },
          { collapsedBefore: 12 },
          { collapsedBefore: 4 },
        ],
        3,
      ),
    ).toEqual([1, 2]);
    expect(
      resolveSlottedPierreHunkIndices(
        [
          { collapsedBefore: 8 },
          { collapsedBefore: 15 },
          { collapsedBefore: 20 },
        ],
        2,
      ),
    ).toEqual([0, 1]);
    expect(resolveSlottedPierreHunkIndices([], 0)).toEqual([]);
  });

  it('renders inline hunk headers and invokes stage/discard callbacks for every hunk in multi-hunk diffs', async () => {
    const user = userEvent.setup();
    const onStageHunk = vi.fn();
    const onDiscardHunk = vi.fn();
    const multiHunks: SimpleDiffHunk[] = [
      {
        old_start: 1,
        old_lines: 2,
        new_start: 1,
        new_lines: 2,
        header: '@@ -1,2 +1,2 @@ function first() {',
        lines: ['-const a = 1;', '+const a = 2;', ' return a;'],
      },
      {
        old_start: 40,
        old_lines: 2,
        new_start: 40,
        new_lines: 2,
        header: '@@ -40,2 +40,2 @@ function second() {',
        lines: ['-const b = 1;', '+const b = 2;', ' return b;'],
      },
    ];

    renderWithProviders(
      <PierreDiffViewer
        path="src/multi.ts"
        hunks={multiHunks}
        hunkActions={{
          mode: 'unstaged',
          onStageHunk,
          onDiscardHunk,
        }}
      />,
    );

    expect(screen.getByTestId('diff-hunk-row-actions-0')).toBeInTheDocument();
    expect(screen.getByTestId('diff-hunk-row-actions-1')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '暂存变更块 #2' }));
    expect(onStageHunk).toHaveBeenCalledTimes(1);
    expect(onStageHunk.mock.calls[0]?.[0]).toBe(1);
    expect(onStageHunk.mock.calls[0]?.[1]).toContain('@@ -40,2 +40,2 @@');

    await user.click(screen.getByRole('button', { name: '丢弃变更块 #1' }));
    expect(onDiscardHunk).toHaveBeenCalledTimes(1);
    expect(onDiscardHunk.mock.calls[0]?.[0]).toBe(0);
    expect(onDiscardHunk.mock.calls[0]?.[1]).toContain('@@ -1,2 +1,2 @@');
  });

  it('catches child mount/ShadowDOM errors on the first pass without double-throwing and recovers when resetKey changes', () => {
    let crashMountCount = 0;
    function ConditionalRefCrash({ shouldCrash }: { shouldCrash: boolean }) {
      if (!shouldCrash) {
        return <div data-testid="healthy-child">recovered</div>;
      }
      return (
        <div
          ref={(node) => {
            if (node !== null) {
              crashMountCount += 1;
              throw new Error('Simulated ShadowDOM render failure');
            }
          }}
        />
      );
    }

    const catchSpy = vi.spyOn(
      DiffRenderErrorBoundary.prototype,
      'componentDidCatch',
    );
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      const { rerender } = render(
        <DiffRenderErrorBoundary
          resetKey="key-a"
          fallback={<div data-testid="boundary-fallback">fallback</div>}
        >
          <ConditionalRefCrash shouldCrash />
        </DiffRenderErrorBoundary>,
      );

      expect(screen.getByTestId('boundary-fallback')).toBeInTheDocument();
      // 严禁首轮恢复渲染因 failedKey 不匹配而二次挂载出错子组件
      expect(crashMountCount).toBe(1);
      expect(catchSpy).toHaveBeenCalledTimes(1);

      // 同一 resetKey 下继续重绘仍保持降级，不重复触发子组件
      rerender(
        <DiffRenderErrorBoundary
          resetKey="key-a"
          fallback={<div data-testid="boundary-fallback">fallback</div>}
        >
          <ConditionalRefCrash shouldCrash />
        </DiffRenderErrorBoundary>,
      );
      expect(screen.getByTestId('boundary-fallback')).toBeInTheDocument();
      expect(crashMountCount).toBe(1);

      // 切换新 resetKey 后自动恢复并渲染正常子组件
      rerender(
        <DiffRenderErrorBoundary
          resetKey="key-b"
          fallback={<div data-testid="boundary-fallback">fallback</div>}
        >
          <ConditionalRefCrash shouldCrash={false} />
        </DiffRenderErrorBoundary>,
      );
      expect(screen.getByTestId('healthy-child')).toHaveTextContent(
        'recovered',
      );
    } finally {
      catchSpy.mockRestore();
      errorSpy.mockRestore();
    }
  });
});
