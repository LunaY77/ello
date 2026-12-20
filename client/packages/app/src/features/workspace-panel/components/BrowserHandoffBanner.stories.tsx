import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  BrowserHandoffBanner,
  type BrowserHandoffBannerProps,
} from './BrowserHandoffBanner';

interface BannerStoryHostProps extends BrowserHandoffBannerProps {
  widthClass?: string;
}

function BannerStoryHost({
  widthClass = 'w-[480px]',
  ...props
}: BannerStoryHostProps) {
  return (
    <div
      className={`max-w-full overflow-hidden rounded-lg border border-border bg-background ${widthClass}`}
    >
      <BrowserHandoffBanner {...props} />
    </div>
  );
}

const meta: Meta<typeof BannerStoryHost> = {
  title: 'Features/WorkspacePanel/BrowserHandoffBanner',
  component: BannerStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof BannerStoryHost>;

export const AgentControlling: Story = {
  args: {
    browserTabId: 'btab_agent_01',
    controlOwner: 'agent',
    controlEpoch: 4,
    agentActive: true,
    handoff: null,
    onTakeover: () => undefined,
  },
};

export const NeedsYouPasskey: Story = {
  args: {
    browserTabId: 'btab_passkey_01',
    controlOwner: 'human',
    controlEpoch: 5,
    handoff: {
      browser_tab_id: 'btab_passkey_01',
      reason: 'passkey',
      origin: 'https://github.com',
    },
    onContinue: () => undefined,
    onCancel: () => undefined,
  },
};

export const HumanTakeoverActive: Story = {
  args: {
    browserTabId: 'btab_human_01',
    controlOwner: 'human',
    controlEpoch: 6,
    handoff: null,
    onContinue: () => undefined,
    onCancel: () => undefined,
  },
};

export const SubmittingLoading: Story = {
  args: {
    browserTabId: 'btab_busy_01',
    controlOwner: 'human',
    controlEpoch: 7,
    submitting: true,
    handoff: {
      browser_tab_id: 'btab_busy_01',
      reason: 'captcha',
      origin: 'https://checkout.example.com',
    },
    onContinue: () => undefined,
    onCancel: () => undefined,
  },
};

export const WorstCase: Story = {
  args: {
    widthClass: 'w-[320px]',
    browserTabId: 'btab_worst_01',
    controlOwner: 'human',
    controlEpoch: 42,
    handoff: {
      browser_tab_id: 'btab_worst_01',
      reason: 'passkey',
      origin:
        'https://enterprise-sso-identity-gateway-very-long-subdomain.internal.example.com',
      message:
        '请在当前企业单点登录页面完成硬件安全密钥（WebAuthn / Passkey）与二次验证码校验，完成后点击继续交回 Agent。',
    },
    onContinue: () => undefined,
    onCancel: () => undefined,
  },
};

export const PaymentWithAttribution: Story = {
  args: {
    widthClass: 'w-[560px]',
    browserTabId: 'btab_pay_attr_01',
    controlOwner: 'human',
    controlEpoch: 9,
    handoff: {
      browser_tab_id: 'btab_pay_attr_01',
      reason: 'payment',
      category: 'payment',
      reason_label: 'RULE_PAYMENT_INTERCEPT_V2',
      trigger_action: 'click',
      initiated_by_bot_name: 'coder',
      domain: 'billing.stripe.com',
      origin: 'https://billing.stripe.com',
    },
    onContinue: () => undefined,
    onCancel: () => undefined,
  },
};

export const AgentDownloadConfirmation: Story = {
  args: {
    widthClass: 'w-[560px]',
    browserTabId: 'btab_dl_attr_01',
    controlOwner: 'human',
    controlEpoch: 10,
    handoff: {
      browser_tab_id: 'btab_dl_attr_01',
      reason: 'permission',
      category: 'download',
      trigger_action: 'download',
      initiated_by_bot_name: 'coder',
      domain: 'github.com',
      origin: 'https://github.com',
      filename: 'report-2026.csv',
      size_bytes: 1_468_006,
    },
    onContinue: () => undefined,
    onCancel: () => undefined,
  },
};
