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
            ? 'Captured 4 interactive landmarks from the current page.'
            : '已从当前页面捕获 4 个可交互控件。',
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

export const PortOfflineError: Story = {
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

export const RendererCrashed: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_crashed',
    initialUrl: 'https://staging.ello.dev/webgl-demo',
    modeOverride: 'desktop',
    initialError: {
      code: 'ERR_RENDERER_CRASHED',
      url: 'https://staging.ello.dev/webgl-demo',
    },
  },
};

export const AgentControlling: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_agent_ctrl',
    initialUrl: 'http://localhost:5173/checkout',
    modeOverride: 'desktop',
    initialControlOwner: 'agent',
    initialControlEpoch: 3,
    agentActive: true,
  },
};

export const NeedsYouHandoff: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_handoff',
    initialUrl: 'https://github.com/sessions/two-factor/webauthn',
    modeOverride: 'desktop',
    initialControlOwner: 'human',
    initialControlEpoch: 4,
    handoff: {
      browser_tab_id: 'btab_story_handoff',
      reason: 'passkey',
      origin: 'https://github.com',
    },
  },
};

export const MultiSubTabs: Story = {
  args: {
    sessionId: 'sess-main',
    initialUrl: 'http://localhost:5173',
    modeOverride: 'desktop',
    initialTabs: [
      {
        browser_tab_id: 'btab_sub_01',
        url: 'http://localhost:5173',
        title: 'Ello App',
      },
      {
        browser_tab_id: 'btab_sub_02',
        url: 'http://localhost:6006',
        title: 'Storybook',
      },
      {
        browser_tab_id: 'btab_sub_03',
        url: 'https://docs.github.com/en/rest',
        title: 'GitHub REST API Documentation',
      },
    ],
  },
};

export const InspectModeActive: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_inspect',
    initialUrl: 'https://www.baidu.com',
    modeOverride: 'desktop',
    initialInspectMode: true,
    devServers: SAMPLE_DEV_SERVERS,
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

export const DarkMode: Story = {
  globals: { theme: 'dark' },
  args: {
    sessionId: 'sess-main',
    initialUrl: 'http://localhost:5173/dashboard',
    modeOverride: 'desktop',
    initialControlOwner: 'agent',
    initialControlEpoch: 2,
    agentActive: true,
    initialTabs: [
      {
        browser_tab_id: 'btab_dark_01',
        url: 'http://localhost:5173/dashboard',
        title: 'Dashboard',
      },
      {
        browser_tab_id: 'btab_dark_02',
        url: 'https://github.com/LunaY77/ello/issues/82',
        title: 'Issue #82',
      },
    ],
  },
};

export const WorstCase: Story = {
  args: {
    sessionId: 'sess-main',
    widthClass: 'w-[320px]',
    initialUrl:
      'https://very-long-staging-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-06/preview?tab=diagnostics&region=us-west-2',
    modeOverride: 'headless',
    initialControlOwner: 'human',
    initialControlEpoch: 19,
    initialTabs: [
      {
        browser_tab_id: 'btab_worst_01',
        url: 'https://very-long-staging-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-06/preview?tab=diagnostics&region=us-west-2',
        title: 'Very Long Staging Deployment Preview Tab Title',
      },
      {
        browser_tab_id: 'btab_worst_02',
        url: 'http://localhost:5173/settings/auth',
        title: 'Auth Settings',
      },
      {
        browser_tab_id: 'btab_worst_03',
        url: 'http://localhost:8765/docs',
        title: 'FastAPI OpenAPI',
      },
    ],
    handoff: {
      browser_tab_id: 'btab_worst_01',
      reason: 'passkey',
      origin: 'https://sso.enterprise-identity-provider.example.com',
    },
    withLocalizedHeadlessSnapshot: true,
  },
};
