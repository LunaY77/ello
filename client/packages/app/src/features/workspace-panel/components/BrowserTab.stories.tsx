import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { BrowserTab, type BrowserTabProps } from './BrowserTab';

import { useI18n } from '@/hooks/use-i18n';

interface BrowserTabStoryHostProps extends Omit<
  BrowserTabProps,
  'url' | 'onUrlChange'
> {
  initialUrl: string;
  widthClass?: string;
  withLocalizedHeadlessSnapshot?: boolean;
}

function BrowserTabStoryHost({
  initialUrl,
  widthClass = 'w-[540px]',
  withLocalizedHeadlessSnapshot = false,
  headlessSnapshot,
  ...props
}: BrowserTabStoryHostProps) {
  const [url, setUrl] = useState(initialUrl);
  const { locale } = useI18n();

  const resolvedSnapshot = withLocalizedHeadlessSnapshot
    ? {
        url: 'http://localhost:5173/settings/auth',
        title:
          locale === 'en'
            ? 'Ello Workbench — Auth Settings'
            : 'Ello 工作台 · 认证设置',
        capturedAt: '09:42:18',
        summary:
          locale === 'en'
            ? 'HeadlessBrowserPool captured 4 interactive landmarks from the current DOM accessibility tree.'
            : 'HeadlessBrowserPool 已从当前无障碍树捕获 4 个可交互控件。',
        elements: [
          {
            ref: 'e1',
            role: 'button',
            name:
              locale === 'en' ? 'Sign in with Passkey' : '使用 Passkey 登录',
          },
          {
            ref: 'e2',
            role: 'link',
            name: locale === 'en' ? 'API Tokens & Keys' : 'API 令牌与密钥',
            href: 'http://localhost:5173/settings/tokens',
          },
          {
            ref: 'e3',
            role: 'textbox',
            name: locale === 'en' ? 'Workspace domain' : '工作区域名',
          },
          {
            ref: 'e4',
            role: 'button',
            name: locale === 'en' ? 'Save changes' : '保存更改',
          },
        ],
      }
    : headlessSnapshot;

  return (
    <div
      className={`h-[640px] max-w-full overflow-hidden rounded-lg border border-border bg-background ${widthClass}`}
    >
      <BrowserTab
        {...props}
        url={url}
        onUrlChange={setUrl}
        headlessSnapshot={resolvedSnapshot}
      />
    </div>
  );
}

const SAMPLE_DEV_SERVERS = [
  {
    port: 5173,
    host: 'localhost',
    url: 'http://localhost:5173',
    processName: 'vite',
  },
  {
    port: 3000,
    host: 'localhost',
    url: 'http://localhost:3000',
    processName: 'next',
  },
  {
    port: 8765,
    host: '127.0.0.1',
    url: 'http://127.0.0.1:8765',
    processName: 'ello-api',
  },
] as const;

const meta: Meta<typeof BrowserTabStoryHost> = {
  title: 'Features/WorkspacePanel/BrowserTab',
  component: BrowserTabStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof BrowserTabStoryHost>;

export const Default: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_default',
    initialUrl: 'http://localhost:5173',
    modeOverride: 'desktop',
    devServers: SAMPLE_DEV_SERVERS,
  },
};

export const Empty: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_empty',
    initialUrl: '',
    modeOverride: 'desktop',
    devServers: SAMPLE_DEV_SERVERS,
  },
};

export const Loading: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_loading',
    initialUrl: 'https://docs.github.com/en/authentication',
    modeOverride: 'desktop',
    initialLoading: true,
    initialSlowLoading: true,
    devServers: SAMPLE_DEV_SERVERS,
  },
};

export const Error: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_error',
    initialUrl: 'http://localhost:4173/preview',
    modeOverride: 'desktop',
    initialError: {
      code: 'ERR_CONNECTION_REFUSED',
      url: 'http://localhost:4173/preview',
    },
    devServers: SAMPLE_DEV_SERVERS,
  },
};

export const Overflow: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_overflow',
    widthClass: 'w-[340px]',
    initialUrl:
      'https://very-long-staging-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-02/preview?tab=diagnostics&region=us-west-2',
    modeOverride: 'headless',
    profiles: [
      {
        id: 'default',
        name: 'Default',
        partitionKey: 'persist:ello-profile-default',
        isDefault: true,
      },
      {
        id: 'enterprise-staging-admin',
        name: 'Enterprise Staging Admin Profile (Read/Write)',
        partitionKey: 'persist:ello-profile-enterprise-staging-admin',
      },
    ],
    initialProfileId: 'enterprise-staging-admin',
    devServers: [
      ...SAMPLE_DEV_SERVERS,
      {
        port: 6006,
        host: 'localhost',
        url: 'http://localhost:6006',
        processName: 'storybook',
      },
      {
        port: 9090,
        host: '127.0.0.1',
        url: 'http://127.0.0.1:9090',
        processName: 'metrics-proxy',
      },
    ],
    handoff: {
      browser_tab_id: 'btab_story_overflow',
      reason: 'passkey',
      origin: 'https://sso.enterprise-identity-provider.example.com',
    },
    withLocalizedHeadlessSnapshot: true,
  },
};

export const NeedsYouHandoff: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_handoff',
    initialUrl: 'https://github.com/sessions/two-factor/webauthn',
    modeOverride: 'desktop',
    devServers: SAMPLE_DEV_SERVERS,
    handoff: {
      browser_tab_id: 'btab_story_handoff',
      reason: 'passkey',
      origin: 'https://github.com',
    },
  },
};

export const HeadlessFallback: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_headless',
    initialUrl: 'http://localhost:5173/settings/auth',
    modeOverride: 'headless',
    devServers: SAMPLE_DEV_SERVERS,
    withLocalizedHeadlessSnapshot: true,
  },
};

export const AgentCursorActive: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_cursor',
    initialUrl: 'http://localhost:5173',
    modeOverride: 'desktop',
    devServers: SAMPLE_DEV_SERVERS,
    agentCursor: {
      browser_tab_id: 'btab_story_cursor',
      x: 42,
      y: 38,
      action: 'click',
      label: 'Click "Run checks"',
    },
  },
};
