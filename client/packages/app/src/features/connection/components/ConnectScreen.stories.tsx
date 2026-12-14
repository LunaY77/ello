import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  ConnectionContext,
  type ConnectionContextValue,
} from '../model/context';
import type { Credentials } from '../model/credentials';
import { b64urlEncodeNoPad } from '../model/pairing';

import { RevokedUnauthorizedCard } from './ConnectionGate';
import { ConnectScreen } from './ConnectScreen';

import { DEFAULT_BASE_URL, type SavedHostProfile } from '@/store/prefs';

const SAMPLE_ENDPOINT_B64 = b64urlEncodeNoPad(
  new TextEncoder().encode('http://100.64.12.8:8765'),
);
const SAMPLE_VALID_URI = `ello://pair?v=1&e=${SAMPLE_ENDPOINT_B64}&c=AAAAAAAAAAAAAAAAAAAAAA&fp=8aF9c2E1xYw&r=u&x=4102444800`;

const SAMPLE_OTHER_HOSTS: SavedHostProfile[] = [
  {
    id: 'host_local',
    name: '本机服务',
    source: 'local',
    baseUrl: 'http://127.0.0.1:8765',
  },
];

function createStoryConnection({
  localAvailable = true,
  pendingConnect = false,
}: {
  localAvailable?: boolean;
  pendingConnect?: boolean;
} = {}): ConnectionContextValue {
  const credentials: Credentials = {
    localAvailable,
    load: () => Promise.resolve(null),
    save: () => Promise.resolve(),
    clear: () => Promise.resolve(),
  };
  return {
    boot: { kind: 'setup', error: null, previous: null },
    credentials,
    connect: () => (pendingConnect ? new Promise(() => {}) : Promise.resolve()),
    switchProfile: () => Promise.resolve(),
    openAddHost: () => undefined,
    cancelAddHost: () => undefined,
    probe: () => Promise.resolve(),
    disconnect: () => Promise.resolve(),
  };
}

const meta = {
  title: 'Connection/ConnectScreen',
  component: ConnectScreen,
  parameters: { layout: 'fullscreen' },
  args: {
    error: null,
    previous: { source: 'local', baseUrl: DEFAULT_BASE_URL },
    canGoBack: true,
  },
  decorators: [
    (Story) => (
      <ConnectionContext.Provider value={createStoryConnection()}>
        <Story />
      </ConnectionContext.Provider>
    ),
  ],
} satisfies Meta<typeof ConnectScreen>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 场景 2A：浅色主题配对接入页（本机服务 + 粘贴配对链接 + 折叠手动入口）。 */
export const Light: Story = {};

/** 场景 2A：暗色主题配对接入页。 */
export const Dark: Story = {
  decorators: [
    (Story) => (
      <div className="dark min-h-dvh bg-background text-foreground">
        <Story />
      </div>
    ),
  ],
};

/** 粘贴有效配对链接后的即时解析预览条（端点 + fp + 角色胶囊）。 */
export const PairingParsed: Story = {
  args: {
    initialPairingUri: SAMPLE_VALID_URI,
  },
};

/** 展开次级「手动填写地址与 Token」表单态。 */
export const ManualExpanded: Story = {
  args: {
    defaultManualOpen: true,
  },
};

/** 验签失败 / 配对码失效时的纯单色 `.security-surface` 提示条。 */
export const VerificationError: Story = {
  args: {
    error: {
      text: '主脑身份校验未通过',
      code: 'FINGERPRINT_MISMATCH',
      detail: null,
    },
    initialPairingUri: SAMPLE_VALID_URI,
  },
};

/** 场景 2B：浅色主题 401 单色吊销重连卡（零大面积红/琥珀铺底）。 */
export const Revoked401Light: Story = {
  render: () => (
    <RevokedUnauthorizedCard
      connection={{
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765',
        profileId: 'host_win_brain',
        name: 'Windows 主脑',
        deviceId: 'dev_01JW8M',
        deviceName: 'Mac 桌面端',
      }}
      otherProfilesOverride={SAMPLE_OTHER_HOSTS}
    />
  ),
};

/** 场景 2B：暗色主题 401 单色吊销重连卡。 */
export const Revoked401Dark: Story = {
  render: () => (
    <div className="dark min-h-dvh bg-background text-foreground">
      <RevokedUnauthorizedCard
        connection={{
          source: 'paired',
          baseUrl: 'http://100.64.12.8:8765',
          profileId: 'host_win_brain',
          name: 'Windows 主脑',
          deviceId: 'dev_01JW8M',
          deviceName: 'Mac 桌面端',
        }}
        otherProfilesOverride={SAMPLE_OTHER_HOSTS}
      />
    </div>
  ),
};
