import type { Meta, StoryObj } from '@storybook/react-vite';
import { useRef } from 'react';

import {
  BrowserViewportStage,
  type BrowserViewportStageProps,
} from './BrowserViewportStage';

interface StageStoryHostProps extends Omit<
  BrowserViewportStageProps,
  | 'hostRef'
  | 'onJumpToUrl'
  | 'onRetry'
  | 'onStopLoading'
  | 'onCopyUrl'
  | 'onOpenExternal'
> {
  widthClass?: string;
}

function StageStoryHost({
  widthClass = 'w-[480px]',
  ...props
}: StageStoryHostProps) {
  const hostRef = useRef<HTMLDivElement>(null);
  return (
    <div
      className={`h-[420px] max-w-full overflow-hidden rounded-lg border border-border bg-background ${widthClass}`}
    >
      <BrowserViewportStage
        {...props}
        hostRef={hostRef}
        onJumpToUrl={() => undefined}
        onRetry={() => undefined}
        onStopLoading={() => undefined}
        onCopyUrl={() => undefined}
        onOpenExternal={() => undefined}
        onOpenTerminal={() => undefined}
        onChangeUrl={() => undefined}
      />
    </div>
  );
}

const meta: Meta<typeof StageStoryHost> = {
  title: 'Features/WorkspacePanel/BrowserViewportStage',
  component: StageStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof StageStoryHost>;

export const Empty: Story = {
  args: {
    browserTabId: 'btab_stage_empty',
    mode: 'desktop',
    url: '',
    loading: false,
    slowLoading: false,
    error: null,
    devServers: [],
    agentCursor: null,
    headlessSnapshot: null,
  },
};

export const PortOffline: Story = {
  args: {
    browserTabId: 'btab_stage_offline',
    mode: 'desktop',
    url: 'http://localhost:5173',
    loading: false,
    slowLoading: false,
    error: {
      code: 'ERR_CONNECTION_REFUSED',
      url: 'http://localhost:5173',
    },
    devServers: [],
    agentCursor: null,
    headlessSnapshot: null,
  },
};

export const RendererCrashed: Story = {
  args: {
    browserTabId: 'btab_stage_crashed',
    mode: 'desktop',
    url: 'https://staging.ello.dev/heavy-canvas',
    loading: false,
    slowLoading: false,
    error: {
      code: 'ERR_RENDERER_CRASHED',
      url: 'https://staging.ello.dev/heavy-canvas',
    },
    devServers: [],
    agentCursor: null,
    headlessSnapshot: null,
  },
};

export const TimedOut: Story = {
  args: {
    browserTabId: 'btab_stage_timeout',
    mode: 'desktop',
    url: 'http://localhost:8765/slow-report',
    loading: false,
    slowLoading: false,
    error: {
      code: 'ERR_TIMED_OUT',
      url: 'http://localhost:8765/slow-report',
    },
    devServers: [],
    agentCursor: null,
    headlessSnapshot: null,
  },
};

export const DarkMode: Story = {
  globals: { theme: 'dark' },
  args: {
    browserTabId: 'btab_stage_dark',
    mode: 'desktop',
    url: 'http://localhost:4173/preview',
    loading: false,
    slowLoading: false,
    error: {
      code: 'ERR_CONNECTION_REFUSED',
      url: 'http://localhost:4173/preview',
    },
    devServers: [],
    agentCursor: null,
    headlessSnapshot: null,
  },
};

export const WorstCase: Story = {
  args: {
    widthClass: 'w-[320px]',
    browserTabId: 'btab_stage_worst',
    mode: 'desktop',
    url: 'https://very-long-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-06/preview',
    loading: false,
    slowLoading: false,
    error: {
      code: 'RENDER_PROCESS_GONE',
      url: 'https://very-long-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-06/preview',
      message:
        'Chromium renderer process exited with code 137 (OOM) while rendering a very large DOM tree.',
    },
    devServers: [],
    agentCursor: null,
    headlessSnapshot: null,
  },
};
