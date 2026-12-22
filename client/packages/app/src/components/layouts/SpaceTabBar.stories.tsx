import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import {
  SpaceTabBar,
  type NewSpaceTabAction,
  type SpaceTabBarProps,
} from './SpaceTabBar';

import type { BotSpaceLayout, SpacePaneKey, SpaceTab } from '@/store/workbench';

function buildManyTabs(count: number): SpaceTab[] {
  const tabs: SpaceTab[] = [
    {
      id: 'home:dev-lead',
      kind: 'home',
      pinned: true,
      title: 'Home',
      botId: 'dev-lead',
    },
  ];
  for (let i = 1; i <= count; i += 1) {
    const mod = i % 4;
    if (mod === 1) {
      tabs.push({
        id: `session:s-${String(i)}`,
        kind: 'session',
        title: `排查路由分屏状态 #${String(i)}`,
        botId: 'dev-lead',
        sessionId: `s-${String(i)}`,
      });
    } else if (mod === 2) {
      tabs.push({
        id: `term:t-${String(i)}`,
        kind: 'terminal',
        title: `zsh · dev-${String(i)}`,
        terminalId: `t-${String(i)}`,
        hasActiveProcess: i === 2,
      });
    } else if (mod === 3) {
      tabs.push({
        id: `browser:b-${String(i)}`,
        kind: 'browser',
        title: `localhost:5173/preview-${String(i)}`,
        browserTabId: `b-${String(i)}`,
        url: 'http://localhost:5173',
      });
    } else {
      tabs.push({
        id: `file:f-${String(i)}`,
        kind: 'file',
        title: `SpaceTabBar-${String(i)}.tsx`,
        filePath: `src/components/layouts/SpaceTabBar-${String(i)}.tsx`,
      });
    }
  }
  return tabs;
}

function InteractiveSpaceTabBar(
  props: Omit<
    SpaceTabBarProps,
    | 'onSelectTab'
    | 'onCloseTab'
    | 'onCreateTab'
    | 'onReorderTab'
    | 'onMoveTabAcrossPanes'
    | 'onToggleSplit'
    | 'onFocusPane'
  >,
) {
  const [layout, setLayout] = useState<BotSpaceLayout>(props.layout);

  const handleCreateTab = (
    action: NewSpaceTabAction,
    targetPane: SpacePaneKey,
  ) => {
    const seq = Date.now() % 1000;
    const nextTab: SpaceTab =
      action === 'draft'
        ? {
            id: `draft:${String(seq)}`,
            kind: 'draft',
            title: '新子会话',
            botId: 'dev-lead',
          }
        : action === 'terminal'
          ? {
              id: `term:${String(seq)}`,
              kind: 'terminal',
              title: `Terminal ${String(seq)}`,
              terminalId: `term:${String(seq)}`,
            }
          : action === 'browser'
            ? {
                id: `browser:${String(seq)}`,
                kind: 'browser',
                title: 'Browser',
                browserTabId: `btab_${String(seq)}`,
                url: '',
              }
            : {
                id: `file:README-${String(seq)}.md`,
                kind: 'file',
                title: 'README.md',
                filePath: 'README.md',
              };

    setLayout((prev) => {
      if (targetPane === 'secondary') {
        const sec = prev.secondary ?? { tabs: [], activeTabId: '' };
        return {
          ...prev,
          secondary: {
            tabs: [...sec.tabs, nextTab],
            activeTabId: nextTab.id,
          },
          focusedPane: 'secondary',
        };
      }
      return {
        ...prev,
        primary: {
          tabs: [...prev.primary.tabs, nextTab],
          activeTabId: nextTab.id,
        },
        focusedPane: 'primary',
      };
    });
  };

  return (
    <div className="h-9 w-[960px] max-w-full overflow-hidden rounded-md border border-border bg-background">
      <SpaceTabBar
        {...props}
        layout={layout}
        onSelectTab={(pane, tabId) => {
          setLayout((prev) => {
            if (pane === 'secondary' && prev.secondary) {
              return {
                ...prev,
                secondary: { ...prev.secondary, activeTabId: tabId },
                focusedPane: 'secondary',
              };
            }
            return {
              ...prev,
              primary: { ...prev.primary, activeTabId: tabId },
              focusedPane: 'primary',
            };
          });
        }}
        onCloseTab={(pane, tabId) => {
          setLayout((prev) => {
            if (pane === 'secondary' && prev.secondary) {
              const nextTabs = prev.secondary.tabs.filter(
                (t) => t.id !== tabId,
              );
              return {
                ...prev,
                secondary:
                  nextTabs.length > 0
                    ? {
                        tabs: nextTabs,
                        activeTabId: nextTabs[0]?.id ?? '',
                      }
                    : null,
                focusedPane: nextTabs.length > 0 ? 'secondary' : 'primary',
              };
            }
            const nextTabs = prev.primary.tabs.filter(
              (t) => t.pinned || t.id !== tabId,
            );
            return {
              ...prev,
              primary: {
                tabs: nextTabs,
                activeTabId: nextTabs[0]?.id ?? '',
              },
            };
          });
        }}
        onCreateTab={handleCreateTab}
        onReorderTab={() => undefined}
        onMoveTabAcrossPanes={() => undefined}
        onToggleSplit={() => {
          setLayout((prev) =>
            prev.secondary
              ? { ...prev, secondary: null, focusedPane: 'primary' }
              : {
                  ...prev,
                  secondary: {
                    tabs: [
                      {
                        id: 'term:split',
                        kind: 'terminal',
                        title: 'Terminal',
                        terminalId: 'term:split',
                      },
                    ],
                    activeTabId: 'term:split',
                  },
                  focusedPane: 'secondary',
                },
          );
        }}
        onFocusPane={(pane) => {
          setLayout((prev) => ({ ...prev, focusedPane: pane }));
        }}
      />
    </div>
  );
}

const meta: Meta<typeof InteractiveSpaceTabBar> = {
  title: 'Layouts/SpaceTabBar',
  component: InteractiveSpaceTabBar,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof InteractiveSpaceTabBar>;

const SAMPLE_BOT = {
  id: 'dev-lead',
  name: 'dev-lead',
  icon: 'code',
  color: 'indigo',
};

export const DefaultBotSpace: Story = {
  args: {
    spaceKind: 'bot',
    botMeta: SAMPLE_BOT,
    layout: {
      primary: {
        tabs: buildManyTabs(3),
        activeTabId: 'home:dev-lead',
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    },
  },
};

export const StressEighteenTabsOverflow: Story = {
  args: {
    spaceKind: 'bot',
    botMeta: SAMPLE_BOT,
    showExpandRightPanel: true,
    layout: {
      primary: {
        tabs: buildManyTabs(18),
        activeTabId: 'session:s-9',
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    },
  },
};

export const SplitTwoPaneActive: Story = {
  args: {
    spaceKind: 'bot',
    botMeta: SAMPLE_BOT,
    layout: {
      primary: {
        tabs: buildManyTabs(4),
        activeTabId: 'home:dev-lead',
      },
      secondary: {
        tabs: [
          {
            id: 'term:sec-1',
            kind: 'terminal',
            title: 'zsh · pytest',
            terminalId: 'term:sec-1',
            hasActiveProcess: true,
          },
          {
            id: 'browser:sec-2',
            kind: 'browser',
            title: 'localhost:5173',
            browserTabId: 'btab_sec2',
            url: 'http://localhost:5173',
          },
        ],
        activeTabId: 'term:sec-1',
      },
      splitRatio: 0.52,
      focusedPane: 'secondary',
    },
  },
};

export const ActiveTerminalClosePopoverAndBgPill: Story = {
  args: {
    spaceKind: 'bot',
    botMeta: SAMPLE_BOT,
    pendingCloseTerminal: {
      pane: 'primary',
      tabId: 'term:t-2',
      commandLabel: 'node dev-server',
      pid: 48219,
      ports: [18765],
    },
    onDismissCloseTerminal: () => undefined,
    onCloseTerminalViewOnly: () => undefined,
    onTerminateAndCloseTerminal: () => undefined,
    backgroundProcesses: [
      {
        id: 'bg-1',
        terminalId: 'term_live_1',
        tabId: 'term:t-2',
        pane: 'primary',
        label: 'node dev-server',
        pid: 48219,
        ports: [18765],
        hasOpenTab: true,
      },
    ],
    onFocusBackgroundProcess: () => undefined,
    onStopBackgroundProcess: () => undefined,
    layout: {
      primary: {
        tabs: buildManyTabs(3),
        activeTabId: 'term:t-2',
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    },
  },
};
