import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect, useState, type ReactElement } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  SideQuestionFoldRow,
  SideQuestionPane,
  SplitWorkbenchCanvas,
  type SideQuestionFoldRowData,
  type SideQuestionMessage,
  type SplitWorkbenchDropPreview,
  type SplitWorkbenchTab,
} from './index';

import { TooltipProvider } from '@/components/ui/tooltip';
import { getPrefsActions } from '@/store/prefs';
import {
  createSinglePaneLayout,
  moveTab,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';

function renderWithTooltip(ui: ReactElement) {
  return render(ui, {
    wrapper: ({ children }) => <TooltipProvider>{children}</TooltipProvider>,
  });
}

const SESSION_ID = 'session:main';
const COMPARE_ID = 'session:compare';
const FILE_ID = 'file:onebot';
const TERM_ID = 'term:go-test';
const WEB_ID = 'browser:preview';
const BTW_ID = 'btw:port-check';

const BASE_TABS: Record<string, SplitWorkbenchTab> = {
  [SESSION_ID]: {
    id: SESSION_ID,
    kind: 'session',
    title: { zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' },
  },
  [COMPARE_ID]: {
    id: COMPARE_ID,
    kind: 'compare_session',
    title: { zh: '连接器设置页重构', en: 'Connector Settings Redesign' },
  },
  [FILE_ID]: {
    id: FILE_ID,
    kind: 'file',
    title: 'onebot.go',
  },
  [TERM_ID]: {
    id: TERM_ID,
    kind: 'terminal',
    title: 'go test',
  },
  [WEB_ID]: {
    id: WEB_ID,
    kind: 'browser',
    title: '127.0.0.1:5173',
  },
  [BTW_ID]: {
    id: BTW_ID,
    kind: 'btw',
    title: { zh: '反向连接要开端口吗？', en: 'Need an open port?' },
  },
};

const FOUR_PANE_LAYOUT: LayoutNode = {
  type: 'split',
  id: 's-1',
  dir: 'row',
  ratio: 0.5,
  a: {
    type: 'split',
    id: 's-2',
    dir: 'col',
    ratio: 0.5,
    a: {
      type: 'group',
      id: 'g-1',
      tabs: [SESSION_ID],
      active: SESSION_ID,
    },
    b: {
      type: 'group',
      id: 'g-3',
      tabs: [TERM_ID],
      active: TERM_ID,
    },
  },
  b: {
    type: 'split',
    id: 's-3',
    dir: 'col',
    ratio: 0.5,
    a: {
      type: 'group',
      id: 'g-2',
      tabs: [FILE_ID, BTW_ID],
      active: FILE_ID,
    },
    b: {
      type: 'group',
      id: 'g-4',
      tabs: [WEB_ID],
      active: WEB_ID,
    },
  },
};

const BTW_MESSAGES: SideQuestionMessage[] = [
  {
    id: 'q1',
    role: 'user',
    content: {
      zh: '反向连接要用户自己开端口吗？',
      en: 'Does reverse mode require opening a port?',
    },
  },
  {
    id: 'a1',
    role: 'assistant',
    content: {
      zh: '正向连接由 Ello 主动连出；反向连接需用户侧开放端口。',
      en: 'Forward mode dials out from Ello; reverse mode requires an open port on the user host.',
    },
  },
];

const CJK_RE = /[\u4e00-\u9fff]/;

function assertNoChineseLeak(root: HTMLElement): void {
  expect(root.textContent).not.toMatch(CJK_RE);
  const interactiveNodes = root.querySelectorAll(
    '[aria-label], [title], [placeholder]',
  );
  for (const node of interactiveNodes) {
    for (const attr of ['aria-label', 'title', 'placeholder']) {
      const val = node.getAttribute(attr);
      if (val) {
        expect(val).not.toMatch(CJK_RE);
      }
    }
  }
}

afterEach(() => {
  cleanup();
  getPrefsActions().setLocale('zh-CN');
});

describe('SplitWorkbench redesign components', () => {
  it('hides the tab header in single-session mode and reveals headers once a tool opens', async () => {
    const user = userEvent.setup();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>(() =>
        createSinglePaneLayout(SESSION_ID),
      );
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          renderTabContent={(tab, ctx) => (
            <div>
              <span>{tab.id}</span>
              {tab.id === SESSION_ID ? (
                <button
                  type="button"
                  onClick={() => {
                    ctx.openTool(FILE_ID);
                  }}
                >
                  open-diff
                </button>
              ) : null}
            </div>
          )}
        />
      );
    }

    renderWithTooltip(<Harness />);

    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-single-session-only',
      'true',
    );
    expect(screen.queryByTestId('pane-header-g-1')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'open-diff' }));

    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-single-session-only',
      'false',
    );
    expect(screen.getByTestId('pane-header-g-1')).toBeInTheDocument();
    expect(screen.getByTestId('pane-header-g-2')).toBeInTheDocument();
    expect(screen.getByTestId(`pane-tab-${FILE_ID}`)).toBeInTheDocument();
  });

  it('never renders a close button for the protected primary session tab while allowing tool tab close', async () => {
    const user = userEvent.setup();
    const onTabClosed = vi.fn();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: {
          type: 'group',
          id: 'g-1',
          tabs: [SESSION_ID, TERM_ID],
          active: SESSION_ID,
        },
        b: {
          type: 'group',
          id: 'g-2',
          tabs: [FILE_ID],
          active: FILE_ID,
        },
      });
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          onTabClosed={onTabClosed}
          renderTabContent={(tab) => <div>{tab.id}</div>}
        />
      );
    }

    renderWithTooltip(<Harness />);

    // 主会话即便同组含多个标签也绝不渲染关闭按钮
    expect(
      screen.queryByTestId(`pane-tab-close-${SESSION_ID}`),
    ).not.toBeInTheDocument();
    // 工具标签具备关闭按钮且点击可关闭并折叠空组
    expect(screen.getByTestId(`pane-tab-close-${FILE_ID}`)).toBeInTheDocument();
    await user.click(screen.getByTestId(`pane-tab-close-${FILE_ID}`));
    expect(onTabClosed).toHaveBeenCalledWith(FILE_ID);
    expect(screen.queryByTestId(`pane-tab-${FILE_ID}`)).not.toBeInTheDocument();
  });

  it('fires merge/promote/close callbacks in SideQuestionPane and blocks merge on streaming or 409 conflict', async () => {
    const user = userEvent.setup();
    const onMerge = vi.fn();
    const onPromote = vi.fn();
    const onClose = vi.fn();

    const { rerender } = renderWithTooltip(
      <SideQuestionPane
        title={{ zh: '反向连接要开端口吗？', en: 'Need an open port?' }}
        messages={BTW_MESSAGES}
        status="ready"
        onMergeConclusion={onMerge}
        onPromote={onPromote}
        onClose={onClose}
      />,
    );

    await user.click(screen.getByTestId('side-question-merge-btn'));
    await user.click(screen.getByTestId('side-question-promote-btn'));
    await user.click(screen.getByTestId('side-question-close-btn'));
    expect(onMerge).toHaveBeenCalledTimes(1);
    expect(onPromote).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);

    // 回复中：禁用带回结论并展示运行中提示
    rerender(
      <SideQuestionPane
        messages={BTW_MESSAGES}
        status="streaming"
        onMergeConclusion={onMerge}
        onPromote={onPromote}
      />,
    );
    expect(screen.getByTestId('side-question-merge-btn')).toBeDisabled();
    expect(screen.getByTestId('side-question-streaming-hint')).toBeVisible();

    // 409 冲突：禁用带回结论并展示 409 提示
    rerender(
      <SideQuestionPane
        messages={BTW_MESSAGES}
        status="ready"
        mergeBlockedReason="conflict_409"
        onMergeConclusion={onMerge}
        onPromote={onPromote}
      />,
    );
    expect(screen.getByTestId('side-question-merge-btn')).toBeDisabled();
    expect(screen.getByTestId('side-question-conflict-hint')).toBeVisible();
  });

  it('supports SideQuestionFoldRow single-line reopen and expanded merged conclusion summary', async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();

    const unmerged: SideQuestionFoldRowData = {
      id: 'sq-unmerged',
      tabId: BTW_ID,
      question: { zh: '反向连接要开端口吗？', en: 'Need an open port?' },
      status: 'ready',
    };

    const { rerender } = renderWithTooltip(
      <SideQuestionFoldRow data={unmerged} onOpen={onOpen} />,
    );
    await user.click(screen.getByTestId('side-question-fold-row-sq-unmerged'));
    expect(onOpen).toHaveBeenCalledWith(unmerged);

    const merged: SideQuestionFoldRowData = {
      ...unmerged,
      id: 'sq-merged',
      status: 'merged',
      conclusionSummary: {
        zh: '正向连接不用开端口。',
        en: 'Forward mode requires no open port.',
      },
    };
    rerender(<SideQuestionFoldRow data={merged} onOpen={onOpen} />);
    expect(
      screen.getByTestId('side-question-conclusion-sq-merged'),
    ).toHaveTextContent('正向连接不用开端口。');
    await user.click(screen.getByTestId('side-question-reopen-sq-merged'));
    expect(onOpen).toHaveBeenLastCalledWith(merged);
  });

  it('shows blocked feedback for 4-pane cap and 320x200 min-size, and give-way space for valid splits', () => {
    const previewMaxPanes: SplitWorkbenchDropPreview = {
      tabId: BTW_ID,
      targetGroupId: 'g-4',
      edge: 'right',
    };

    const { rerender } = renderWithTooltip(
      <SplitWorkbenchCanvas
        layout={FOUR_PANE_LAYOUT}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 720 }}
        previewDrop={previewMaxPanes}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );

    expect(screen.getByTestId('split-pane-g-4')).toHaveAttribute(
      'data-drop-rejected',
      'max_panes',
    );
    expect(screen.getByTestId('pane-drop-reject-g-4')).toBeVisible();

    // 1280×360 下再纵向拆格会使叶节点高 180px < 200px，触发 320×200 最小尺寸拒绝
    const twoPane: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: [FILE_ID, TERM_ID],
        active: FILE_ID,
      },
    };
    rerender(
      <SplitWorkbenchCanvas
        layout={twoPane}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 360 }}
        previewDrop={{ tabId: TERM_ID, targetGroupId: 'g-2', edge: 'bottom' }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-drop-rejected',
      'min_size',
    );

    // 合法拆格触发真实让位 give-bottom
    rerender(
      <SplitWorkbenchCanvas
        layout={twoPane}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 720 }}
        previewDrop={{ tabId: TERM_ID, targetGroupId: 'g-2', edge: 'bottom' }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-give-edge',
      'bottom',
    );
    expect(screen.getByTestId('pane-drop-slot-g-2-bottom')).toBeVisible();
  });

  it('supports maximize with Esc restore, split double-click reset to 50/50, and stable tabId mount preservation', async () => {
    const user = userEvent.setup();
    const mountCounts: Record<string, number> = {};

    function MountProbe({ id }: { id: string }) {
      useEffect(() => {
        mountCounts[id] = (mountCounts[id] ?? 0) + 1;
      }, [id]);
      return <div data-testid={`probe-${id}`}>{id}</div>;
    }

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.65,
        a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
        b: { type: 'group', id: 'g-2', tabs: [FILE_ID], active: FILE_ID },
      });
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setLayout((prev) =>
                moveTab(prev, FILE_ID, 'g-1', 'left', {
                  width: 1280,
                  height: 720,
                }),
              );
            }}
          >
            swap-file-left
          </button>
          <SplitWorkbenchCanvas
            layout={layout}
            onLayoutChange={setLayout}
            tabs={BASE_TABS}
            protectedSessionTabId={SESSION_ID}
            viewportOverride={{ width: 1280, height: 720 }}
            renderTabContent={(tab) => <MountProbe id={tab.id} />}
          />
        </div>
      );
    }

    renderWithTooltip(<Harness />);

    // 放大并按 Esc 还原
    await user.click(screen.getByTestId('pane-maximize-g-2'));
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'false',
    );

    // 双击分割线复位 50/50
    const resizer = screen.getByTestId('split-resizer-s-1');
    expect(resizer).toHaveAttribute('aria-valuenow', '65');
    fireEvent.doubleClick(resizer);
    expect(resizer).toHaveAttribute('aria-valuenow', '50');

    // 跨格换位后，主会话与文件标签组件实例均不重建（mountCount === 1）
    expect(mountCounts[SESSION_ID]).toBe(1);
    expect(mountCounts[FILE_ID]).toBe(1);
    await user.click(screen.getByRole('button', { name: 'swap-file-left' }));
    expect(mountCounts[SESSION_ID]).toBe(1);
    expect(mountCounts[FILE_ID]).toBe(1);
  });

  it('compacts 960px to max 2 panes without losing tabs and shows dismissible overlay at 720px', async () => {
    const user = userEvent.setup();
    const threePane: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
      b: {
        type: 'split',
        id: 's-2',
        dir: 'col',
        ratio: 0.5,
        a: { type: 'group', id: 'g-2', tabs: [FILE_ID], active: FILE_ID },
        b: { type: 'group', id: 'g-3', tabs: [TERM_ID], active: TERM_ID },
      },
    };

    const viewport960: ViewportSize = { width: 960, height: 700 };
    const { rerender } = renderWithTooltip(
      <SplitWorkbenchCanvas
        layout={threePane}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={viewport960}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );

    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '2',
    );
    // 全部 3 个标签仍保留可见（未丢标签）
    expect(screen.getByTestId(`pane-tab-${SESSION_ID}`)).toBeInTheDocument();
    expect(screen.getByTestId(`pane-tab-${FILE_ID}`)).toBeInTheDocument();
    expect(screen.getByTestId(`pane-tab-${TERM_ID}`)).toBeInTheDocument();

    // 720px：旁栏覆盖主会话，可点击关闭后重开
    rerender(
      <SplitWorkbenchCanvas
        layout={threePane}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 720, height: 640 }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
    await user.click(screen.getByTestId('narrow-close-overlay-btn'));
    expect(screen.queryByTestId('narrow-side-overlay')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('narrow-reopen-side-btn'));
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
  });

  it('prevents duplicating the same session in side-by-side compare', async () => {
    const user = userEvent.setup();
    const onDuplicate = vi.fn();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>(() =>
        createSinglePaneLayout(SESSION_ID),
      );
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          onDuplicateCompareRejected={onDuplicate}
          renderTabContent={(tab, ctx) => (
            <div>
              <span>{tab.id}</span>
              <button
                type="button"
                onClick={() => {
                  ctx.openCompare(SESSION_ID);
                }}
              >
                compare-same
              </button>
              <button
                type="button"
                onClick={() => {
                  ctx.openCompare(COMPARE_ID);
                }}
              >
                compare-other
              </button>
            </div>
          )}
        />
      );
    }

    renderWithTooltip(<Harness />);
    await user.click(screen.getByRole('button', { name: 'compare-same' }));
    expect(onDuplicate).toHaveBeenCalledWith(SESSION_ID);
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '1',
    );

    await user.click(screen.getByRole('button', { name: 'compare-other' }));
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '2',
    );
  });

  it('commits a 4-way split via HTML5 drag-and-drop with live give-way state', () => {
    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
        b: {
          type: 'group',
          id: 'g-2',
          tabs: [FILE_ID, TERM_ID],
          active: FILE_ID,
        },
      });
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          renderTabContent={(tab) => <div>{tab.id}</div>}
        />
      );
    }

    renderWithTooltip(<Harness />);

    const store = new Map<string, string>();
    const dataTransfer = {
      setData: (type: string, value: string) => {
        store.set(type, value);
      },
      getData: (type: string) => store.get(type) ?? '',
      effectAllowed: 'move',
      dropEffect: 'move',
    };

    fireEvent.dragStart(screen.getByTestId(`pane-tab-${TERM_ID}`), {
      dataTransfer,
    });

    const dropTarget = screen.getByTestId('pane-drop-target-g-2');
    vi.spyOn(dropTarget, 'getBoundingClientRect').mockReturnValue({
      left: 640,
      top: 0,
      right: 1280,
      bottom: 720,
      width: 640,
      height: 720,
      x: 640,
      y: 0,
      toJSON: () => ({}),
    });

    const dragOverEvent = new MouseEvent('dragover', {
      bubbles: true,
      cancelable: true,
      clientX: 960,
      clientY: 660,
    });
    Object.defineProperty(dragOverEvent, 'dataTransfer', {
      value: dataTransfer,
    });
    fireEvent(dropTarget, dragOverEvent);
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-give-edge',
      'bottom',
    );

    const dropEvent = new MouseEvent('drop', {
      bubbles: true,
      cancelable: true,
      clientX: 960,
      clientY: 660,
    });
    Object.defineProperty(dropEvent, 'dataTransfer', {
      value: dataTransfer,
    });
    fireEvent(dropTarget, dropEvent);
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '3',
    );
  });

  it('renders zero leaked Chinese text or labels when locale is English', () => {
    getPrefsActions().setLocale('en');

    const foldRow: SideQuestionFoldRowData = {
      id: 'sq-en',
      tabId: BTW_ID,
      question: { zh: '反向连接要开端口吗？', en: 'Need an open port?' },
      status: 'merged',
      conclusionSummary: {
        zh: '正向连接不用开端口。',
        en: 'Forward mode requires no open port.',
      },
    };

    const { container } = renderWithTooltip(
      <div>
        <SplitWorkbenchCanvas
          layout={FOUR_PANE_LAYOUT}
          onLayoutChange={() => undefined}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          previewDrop={{ tabId: BTW_ID, targetGroupId: 'g-4', edge: 'right' }}
          renderTabContent={(tab, ctx) =>
            tab.kind === 'btw' ? (
              <SideQuestionPane
                title={tab.title}
                messages={BTW_MESSAGES}
                status="ready"
                mergeBlockedReason="conflict_409"
                onClose={ctx.closeSelf}
              />
            ) : (
              <div>
                <SideQuestionFoldRow data={foldRow} onOpen={() => undefined} />
              </div>
            )
          }
        />
        <SideQuestionPane
          messages={BTW_MESSAGES}
          status="streaming"
          onClose={() => undefined}
        />
      </div>,
    );

    assertNoChineseLeak(container);
  });
});
