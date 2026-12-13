import type { Meta, StoryObj } from '@storybook/react-vite';
import { userEvent, within } from 'storybook/test';

import {
  ConnectionContext,
  type ConnectionContextValue,
} from '../model/context';
import type { Credentials } from '../model/credentials';

import { ConnectScreen } from './ConnectScreen';

import { DEFAULT_BASE_URL } from '@/store/prefs';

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
  },
  decorators: [
    (Story) => (
      <ConnectionContext.Provider value={createStoryConnection()}>
        {Story()}
      </ConnectionContext.Provider>
    ),
  ],
} satisfies Meta<typeof ConnectScreen>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：桌面端检测到本机服务，优先提供一键连接本机入口。 */
export const Default: Story = {};

/** 空态：Web 版或无本机服务，直接显示手工填写地址与 Token 表单。 */
export const Empty: Story = {
  args: {
    error: null,
    previous: null,
  },
  decorators: [
    (Story) => (
      <ConnectionContext.Provider
        value={createStoryConnection({ localAvailable: false })}
      >
        {Story()}
      </ConnectionContext.Provider>
    ),
  ],
};

/** 加载态：正在读取本机 Token 并建立连接。 */
export const Loading: Story = {
  decorators: [
    (Story) => (
      <ConnectionContext.Provider
        value={createStoryConnection({ pendingConnect: true })}
      >
        {Story()}
      </ConnectionContext.Provider>
    ),
  ],
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(
      canvas.getByRole('button', { name: /使用这台(?: Mac |电脑)上的 Ello/ }),
    );
  },
};

/** 异常态：Token 被拒绝，保留地址并显示错误码与提示。 */
export const Error: Story = {
  args: {
    error: { text: 'Token 无效，请重新获取', code: 'A0001', detail: null },
    previous: { source: 'manual', baseUrl: 'https://ello.example.com' },
  },
};

/** 溢出与窄屏边界：超长远端地址与长错误文案在窄容器内正常折行。 */
export const Overflow: Story = {
  args: {
    error: {
      text: '无法连接到远端服务：TLS 证书校验失败或网关返回了非预期的上游超时响应，请检查地址与端口配置。',
      code: 'N0002',
      detail: null,
    },
    previous: {
      source: 'manual',
      baseUrl:
        'https://very-long-internal-gateway-subdomain.engineering.example.com:18765',
    },
  },
  decorators: [
    (Story) => (
      <div className="mx-auto w-[340px] border border-border">{Story()}</div>
    ),
  ],
};
