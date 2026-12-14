import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  ConnectionContext,
  type ConnectionContextValue,
} from '../model/context';
import type { Credentials } from '../model/credentials';

import { HostSwitcher } from './HostSwitcher';

import type { SavedHostProfile } from '@/store/prefs';

const SAMPLE_PROFILES: SavedHostProfile[] = [
  {
    id: 'host_win_brain',
    name: 'Windows 主脑',
    source: 'paired',
    baseUrl: 'http://100.64.12.8:8765',
    deviceId: 'dev_01JW8M',
  },
  {
    id: 'host_local',
    name: '本机服务',
    source: 'local',
    baseUrl: 'http://127.0.0.1:8765',
  },
  {
    id: 'host_test_brain',
    name: '测试主脑',
    source: 'paired',
    baseUrl: 'http://100.64.19.42:8765',
  },
];

function createStoryContext(): ConnectionContextValue {
  const credentials: Credentials = {
    localAvailable: true,
    load: () => Promise.resolve(null),
    save: () => Promise.resolve(),
    clear: () => Promise.resolve(),
  };
  return {
    boot: { kind: 'setup', error: null, previous: null },
    credentials,
    connect: () => Promise.resolve(),
    switchProfile: () => Promise.resolve(),
    openAddHost: () => undefined,
    cancelAddHost: () => undefined,
    probe: () => Promise.resolve(),
    disconnect: () => Promise.resolve(),
  };
}

const meta = {
  title: 'Connection/HostSwitcher',
  component: HostSwitcher,
  args: {
    defaultOpen: true,
    profilesOverride: SAMPLE_PROFILES,
    activeProfileIdOverride: 'host_win_brain',
    statusByProfileId: {
      host_win_brain: 'live',
      host_local: 'live',
      host_test_brain: 'offline',
    },
  },
  decorators: [
    (Story) => (
      <ConnectionContext.Provider value={createStoryContext()}>
        <div className="flex h-[280px] w-[256px] flex-col justify-end border-r border-border bg-sidebar">
          <Story />
        </div>
      </ConnectionContext.Provider>
    ),
  ],
} satisfies Meta<typeof HostSwitcher>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 场景 1：浅色主题侧栏底部多主机秒切弹出面板。 */
export const Light: Story = {};

/** 场景 1：暗色主题侧栏底部多主机秒切弹出面板。 */
export const Dark: Story = {
  decorators: [
    (Story) => (
      <div className="dark bg-background p-4 text-foreground">
        <Story />
      </div>
    ),
  ],
};

/** 连接中态：主机状态圆点转为中性灰。 */
export const Connecting: Story = {
  args: {
    defaultOpen: false,
    statusByProfileId: {
      host_win_brain: 'connecting',
      host_local: 'live',
      host_test_brain: 'offline',
    },
  },
};
