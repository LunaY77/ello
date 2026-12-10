import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { TabBar } from './TabBar';

import type { MainTab } from '@/store/workbench';

const SAMPLE_TABS: MainTab[] = [
  { id: 'bot:dev', kind: 'bot', botId: 'dev', title: '@dev-lead' },
  {
    id: 'session:1',
    kind: 'session',
    sessionId: '1',
    title: 'Batch 2 壳层对齐',
  },
  { id: 'new', kind: 'new', title: '新对话' },
];

const OVERFLOW_TABS: MainTab[] = Array.from({ length: 20 }, (_, i) => ({
  id: `session:${i + 1}`,
  kind: i % 3 === 0 ? 'bot' : 'session',
  title:
    i === 0
      ? '超长标签页标题测试-Electron-macOS-hiddenInset-trafficLightPosition-0px-alignment'
      : `Session #${i + 1} · Worktree ${i + 1}`,
}));

const meta = {
  title: 'Layouts/TabBar',
  component: TabBar,
  decorators: [
    (Story) => (
      <div className="flex h-9 w-full max-w-[780px] items-center border border-border bg-background">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof TabBar>;

export default meta;
type Story = StoryObj<typeof meta>;

function InteractiveTabBar({
  initialActive,
}: {
  initialActive: string | null;
}) {
  const [tabs, setTabs] = useState<MainTab[]>(SAMPLE_TABS);
  const [active, setActive] = useState<string | null>(initialActive);
  return (
    <TabBar
      tabs={tabs}
      activeTabId={active}
      onSelectTab={(tab) => {
        setActive(tab.id);
      }}
      onCloseTab={(id) => {
        setTabs((prev) => prev.filter((item) => item.id !== id));
      }}
      onNewTab={() => {
        const nextId = `new:${tabs.length + 1}`;
        setTabs((prev) => [
          ...prev,
          { id: nextId, kind: 'new', title: '新对话' },
        ]);
        setActive(nextId);
      }}
    />
  );
}

export const Default: Story = {
  args: {
    tabs: SAMPLE_TABS,
    activeTabId: 'session:1',
    onSelectTab: () => {},
    onCloseTab: () => {},
    onNewTab: () => {},
  },
  render: (args) => <InteractiveTabBar initialActive={args.activeTabId} />,
};

export const Empty: Story = {
  args: {
    tabs: [],
    activeTabId: null,
    onSelectTab: () => {},
    onCloseTab: () => {},
    onNewTab: () => {},
  },
};

export const WorstCase20TabsOverflow: Story = {
  args: {
    tabs: OVERFLOW_TABS,
    activeTabId: 'session:1',
    onSelectTab: () => {},
    onCloseTab: () => {},
    onNewTab: () => {},
  },
};
