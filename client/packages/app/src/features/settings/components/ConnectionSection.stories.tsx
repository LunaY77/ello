import type { Meta, StoryObj } from '@storybook/react-vite';

import { ConnectionSection } from './ConnectionSection';
import {
  connectionOf,
  DEGRADED_HEALTH,
  HEALTHY_HEALTH,
  OVERFLOW_HEALTH,
} from './settings-story-data';
import { SettingsStoryBoundary } from './SettingsStoryBoundary';

import { b64urlEncodeNoPad } from '@/features/connection';
import type {
  DesktopHostInfo,
  DeviceView,
  PairingCodeResponse,
} from '@/lib/api';
import type { SavedHostProfile } from '@/store/prefs';

const FIXED_NOW_MS = Date.parse('2026-12-13T12:00:00.000Z');

const STORY_DEVICES: DeviceView[] = [
  {
    id: 'dev_node_mac',
    name: 'MacBook Pro',
    role: 'execution_node',
    platform: 'macos',
    scopes: ['host:bridge'],
    token_prefix: '01MACPRO',
    host_id: 'macbook-pro',
    online: true,
    capabilities: ['macos_computer_use', 'webview_browser'],
    created_at: '2026-12-10T08:00:00.000Z',
    last_seen_at: '2026-12-13T11:59:57.000Z',
    revoked_at: null,
  },
  {
    id: 'dev_node_bj',
    name: 'Tencent Cloud BJ',
    role: 'execution_node',
    platform: 'linux',
    scopes: ['host:bridge'],
    token_prefix: '01TENCEN',
    host_id: 'tencent-cloud-bj',
    online: true,
    capabilities: ['linux_shell', 'docker_ops'],
    created_at: '2026-12-11T08:00:00.000Z',
    last_seen_at: '2026-12-13T11:59:48.000Z',
    revoked_at: null,
  },
  {
    id: 'dev_01JW8M',
    name: 'Mac 桌面端',
    role: 'ui_client',
    platform: 'macos',
    scopes: ['api:read', 'api:write'],
    token_prefix: '01JW8MAB',
    host_id: null,
    online: true,
    capabilities: [],
    created_at: '2026-12-09T08:00:00.000Z',
    last_seen_at: '2026-12-13T11:59:58.000Z',
    revoked_at: null,
  },
  {
    id: 'dev_pixel_9',
    name: 'Pixel 9',
    role: 'ui_client',
    platform: 'android',
    scopes: ['api:read', 'api:write'],
    token_prefix: '01PIXEL9',
    host_id: null,
    online: true,
    capabilities: [],
    created_at: '2026-12-10T08:00:00.000Z',
    last_seen_at: '2026-12-13T11:58:00.000Z',
    revoked_at: null,
  },
  {
    id: 'dev_macbook_air',
    name: 'MacBook Air',
    role: 'ui_client',
    platform: 'macos',
    scopes: ['api:read', 'api:write'],
    token_prefix: '01MACAIR',
    host_id: null,
    online: false,
    capabilities: [],
    created_at: '2026-12-01T08:00:00.000Z',
    last_seen_at: '2026-12-10T12:00:00.000Z',
    revoked_at: null,
  },
];

const STORY_HOSTS: DesktopHostInfo[] = [
  {
    host_id: 'macbook-pro',
    connection_id: 'conn_mac_1',
    capabilities: ['macos_computer_use', 'webview_browser'],
    connected_at: '2026-12-13T09:00:00.000Z',
    last_heartbeat_at: '2026-12-13T11:59:57.000Z',
    healthy: true,
  },
];

const STORY_PROFILES: SavedHostProfile[] = [
  {
    id: 'host_win_brain',
    name: 'Windows 主脑',
    source: 'paired',
    baseUrl: 'http://100.64.12.8:8765',
    deviceId: 'dev_01JW8M',
    deviceName: 'Mac 桌面端',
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

const STORY_PAIRING_CODE: PairingCodeResponse = {
  pair_id: 'pair_story_1',
  uri: `ello://pair?v=1&e=${b64urlEncodeNoPad(new TextEncoder().encode('http://100.64.12.8:8765'))}&c=StoryPairCode12345678A&fp=8aF9c2E1xYw&r=u&x=4102444800`,
  code_preview: 'Stor...6789',
  role: 'ui_client',
  label: null,
  transport_hint: 'direct',
  expires_at: '2026-12-13T12:04:59.000Z',
};

const meta = {
  title: 'Settings/ConnectionSection',
  component: ConnectionSection,
  args: {
    devicesOverride: STORY_DEVICES,
    hostsOverride: STORY_HOSTS,
    profilesOverride: STORY_PROFILES,
    currentDeviceIdOverride: 'dev_01JW8M',
    statusByProfileId: {
      host_win_brain: 'live',
      host_local: 'live',
      host_test_brain: 'offline',
    },
    nowMsOverride: FIXED_NOW_MS,
  },
  decorators: [
    (Story) => (
      <div className="mx-auto min-h-[120px] w-full max-w-[720px] py-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ConnectionSection>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 场景 3：浅色主题「服务连接」+「已配对设备与执行节点」+「已保存主机」。 */
export const Light: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{
          source: 'paired',
          baseUrl: 'http://100.64.12.8:8765',
          profileId: 'host_win_brain',
          name: 'Windows 主脑',
          deviceId: 'dev_01JW8M',
        }}
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        theme="light"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

/** 场景 3：暗色主题「服务连接」+「已配对设备与执行节点」+「已保存主机」。 */
export const Dark: Story = {
  decorators: [
    (Story) => (
      <div className="dark rounded-xl bg-background p-6 text-foreground">
        <SettingsStoryBoundary
          savedConnection={{
            source: 'paired',
            baseUrl: 'http://100.64.12.8:8765',
            profileId: 'host_win_brain',
            name: 'Windows 主脑',
            deviceId: 'dev_01JW8M',
          }}
          connection={connectionOf({ health: HEALTHY_HEALTH })}
          theme="dark"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

/** 场景 4：浅色主题「添加设备」白底高对比 QR 配对码弹窗。 */
export const AddDeviceModalLight: Story = {
  args: {
    defaultAddDeviceOpen: true,
    initialCodeOverride: STORY_PAIRING_CODE,
    remainingSecondsOverride: 299,
  },
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{
          source: 'paired',
          baseUrl: 'http://100.64.12.8:8765',
          profileId: 'host_win_brain',
          name: 'Windows 主脑',
          deviceId: 'dev_01JW8M',
        }}
        connection={connectionOf({ health: HEALTHY_HEALTH })}
        theme="light"
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

/** 场景 4：暗色主题「添加设备」白底高对比 QR 配对码弹窗。 */
export const AddDeviceModalDark: Story = {
  args: {
    defaultAddDeviceOpen: true,
    initialCodeOverride: STORY_PAIRING_CODE,
    remainingSecondsOverride: 299,
  },
  decorators: [
    (Story) => (
      <div className="dark rounded-xl bg-background p-6 text-foreground">
        <SettingsStoryBoundary
          savedConnection={{
            source: 'paired',
            baseUrl: 'http://100.64.12.8:8765',
            profileId: 'host_win_brain',
            name: 'Windows 主脑',
            deviceId: 'dev_01JW8M',
          }}
          connection={connectionOf({ health: HEALTHY_HEALTH })}
          theme="dark"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};

export const Empty: Story = {
  args: {
    devicesOverride: [],
    hostsOverride: [],
  },
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{
          source: 'local',
          baseUrl: 'http://127.0.0.1:8765',
        }}
        connection={connectionOf({ health: null })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Loading: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        connection={connectionOf({ phase: 'connecting', health: null })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Offline: Story = {
  decorators: [
    (Story) => (
      <SettingsStoryBoundary
        savedConnection={{
          source: 'manual',
          baseUrl: 'https://ello.example.com',
        }}
        connection={connectionOf({
          phase: 'offline',
          health: DEGRADED_HEALTH,
        })}
      >
        <Story />
      </SettingsStoryBoundary>
    ),
  ],
};

export const Overflow: Story = {
  args: {
    devicesOverride: [
      {
        id: 'dev_node_mac_overflow',
        name: 'MacBook Pro',
        role: 'execution_node',
        platform: 'macos',
        scopes: ['host:bridge'],
        token_prefix: '01MACPRO',
        host_id: 'macbook-pro',
        online: true,
        capabilities: [
          'macos_computer_use',
          'webview_browser',
          'local_shell',
          'docker_ops',
          'gpu_inference',
        ],
        created_at: '2026-12-10T08:00:00.000Z',
        last_seen_at: '2026-12-13T11:59:57.000Z',
        revoked_at: null,
      },
      ...STORY_DEVICES.slice(2),
    ],
  },
  decorators: [
    (Story) => (
      <div className="w-[360px] border border-border bg-background p-4">
        <SettingsStoryBoundary
          savedConnection={{
            source: 'manual',
            baseUrl:
              'https://ello-gateway.internal.example.com:18765/workspaces/team-alpha/environments/production/shell',
          }}
          connection={connectionOf({ health: OVERFLOW_HEALTH })}
          theme="light"
        >
          <Story />
        </SettingsStoryBoundary>
      </div>
    ),
  ],
};
