import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { AgySignInCard } from './AgySignInCard';

const FIXED_NOW_MS = Date.parse('2026-12-12T10:00:00.000Z');
const EXPIRES_AT = '2026-12-12T10:04:32.000Z';
const SAMPLE_OAUTH_URL =
  'https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=agy_login_story_001';

const meta = {
  title: 'Settings/AgySignInCard',
  component: AgySignInCard,
  args: {
    intent: 'sign_in',
    nowMsOverride: FIXED_NOW_MS,
    onSignedIn: fn(),
    onCancel: fn(),
    onOpenBrowser: fn(),
    onCopyUrl: fn(),
  },
  decorators: [
    (Story) => (
      <div className="w-[460px] p-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof AgySignInCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 未启动态：展示发起 Google 登录入口。 */
export const Idle: Story = {
  args: {
    initialFlow: null,
  },
};

/** 启动中态：正在拉起 `agy acp --login` 并等待 OAuth 链接。 */
export const Starting: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_starting',
      intent: 'sign_in',
      phase: 'starting',
      url: null,
      opens_host_browser: true,
      expires_at: EXPIRES_AT,
      error: null,
    },
  },
};

/** 等待浏览器授权态：支持打开浏览器、复制链接或手动粘贴授权码/回调 URL。 */
export const WaitingForBrowser: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_waiting',
      intent: 'sign_in',
      phase: 'waiting',
      url: SAMPLE_OAUTH_URL,
      opens_host_browser: true,
      expires_at: EXPIRES_AT,
      error: null,
    },
  },
};

/** 校验中态：已提交授权码，正在等待 `agy acp --login` 完成验证。 */
export const Verifying: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_verifying',
      intent: 'sign_in',
      phase: 'verifying',
      url: SAMPLE_OAUTH_URL,
      opens_host_browser: true,
      expires_at: EXPIRES_AT,
      error: null,
    },
  },
};

/** 登录成功态：Google 账号已授权完成。 */
export const SignedIn: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_ok',
      intent: 'sign_in',
      phase: 'signedIn',
      url: null,
      opens_host_browser: true,
      expires_at: null,
      error: null,
    },
  },
};

/** 失败态：缺少有效订阅（`SUBSCRIPTION_REQUIRED`）。 */
export const SubscriptionRequiredError: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_nosub',
      intent: 'sign_in',
      phase: 'failed',
      url: null,
      opens_host_browser: true,
      expires_at: null,
      error: 'SUBSCRIPTION_REQUIRED',
    },
  },
};

/** 失败态：授权码过期或无效（`invalid_grant`）。 */
export const InvalidGrantError: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_badcode',
      intent: 'change_account',
      phase: 'failed',
      url: null,
      opens_host_browser: true,
      expires_at: null,
      error: 'invalid_grant',
    },
  },
};

/** 超时态：超过 5 分钟未完成授权。 */
export const Expired: Story = {
  args: {
    initialFlow: {
      flow_id: 'agy_login_expired',
      intent: 'sign_in',
      phase: 'expired',
      url: null,
      opens_host_browser: true,
      expires_at: '2026-12-12T09:59:59.000Z',
      error: '登录已超过 5 分钟超时，请重新发起 Google 登录。',
    },
  },
};

/** 极端边界态：窄宽容器下超长错误诊断信息不溢出不破版。 */
export const WorstCaseOverflow: Story = {
  args: {
    intent: 'change_account',
    initialFlow: {
      flow_id: 'agy_login_overflow',
      intent: 'change_account',
      phase: 'failed',
      url: null,
      opens_host_browser: false,
      expires_at: null,
      error:
        'Antigravity 登录失败：oauth2/v2/token_exchange_error_unrecoverable_enterprise_gateway_proxy_rejection_with_extremely_long_diagnostic_identifier_20261212_0001',
    },
  },
  decorators: [
    (Story) => (
      <div className="w-[320px] p-3">
        <Story />
      </div>
    ),
  ],
};
