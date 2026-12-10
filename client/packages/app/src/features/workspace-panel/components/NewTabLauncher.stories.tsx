import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect } from 'react';

import { NewTabLauncher } from './NewTabLauncher';

import { DEFAULT_RP_TABS, patchWorkbenchState } from '@/store/workbench';

function NewTabLauncherStoryHost({
  botId = 'dev-lead',
  query = '',
}: {
  botId?: string | null;
  query?: string;
}) {
  useLayoutEffect(() => {
    patchWorkbenchState({
      rpTabs: [...DEFAULT_RP_TABS],
      activeTab: 'launcher',
      launcherQuery: query,
    });
  }, [query]);

  return (
    <div className="h-[640px] w-[440px] max-w-full overflow-hidden rounded-lg border border-border bg-sidebar">
      <NewTabLauncher
        botId={botId}
        browserUrl="http://localhost:5173"
        onOpenBrowserUrl={() => undefined}
      />
    </div>
  );
}

const meta: Meta<typeof NewTabLauncherStoryHost> = {
  title: 'Features/WorkspacePanel/NewTabLauncher',
  component: NewTabLauncherStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof NewTabLauncherStoryHost>;

export const Default: Story = {
  args: {
    botId: 'dev-lead',
    query: '',
  },
};

export const FilteredFiles: Story = {
  args: {
    botId: 'dev-lead',
    query: 'permissions',
  },
};

export const UrlDetection: Story = {
  args: {
    botId: 'dev-lead',
    query: 'localhost:3000/dashboard',
  },
};

export const NoResults: Story = {
  args: {
    botId: 'dev-lead',
    query: 'nonexistent-keyword-xyz',
  },
};
