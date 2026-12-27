import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { BrowserTab, type BrowserTabProps } from './BrowserTab';

interface BrowserTabStoryHostProps extends Omit<
  BrowserTabProps,
  'url' | 'onUrlChange'
> {
  initialUrl: string;
  widthClass?: string;
}

function BrowserTabStoryHost({
  initialUrl,
  widthClass = 'w-[540px]',
  ...props
}: BrowserTabStoryHostProps) {
  const [url, setUrl] = useState(initialUrl);

  return (
    <div
      className={`h-[640px] max-w-full overflow-hidden rounded-lg border border-border bg-background ${widthClass}`}
    >
      <BrowserTab {...props} url={url} onUrlChange={setUrl} />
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
  title: 'WorkspacePanel/BrowserTab',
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

export const WebGuidanceFallback: Story = {
  args: {
    sessionId: 'sess-main',
    browserTabId: 'btab_story_web_fallback',
    initialUrl: 'http://localhost:5173/settings/auth',
    modeOverride: 'headless',
    devServers: SAMPLE_DEV_SERVERS,
  },
};

export const WorstCase: Story = {
  args: {
    sessionId: 'sess-main',
    widthClass: 'w-[320px]',
    initialUrl:
      'https://very-long-staging-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-06/preview?tab=diagnostics&region=us-west-2',
    modeOverride: 'headless',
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
        title: 'Ello OpenAPI',
      },
    ],
  },
};
