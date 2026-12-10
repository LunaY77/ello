import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';

import { AddProjectDialog } from './AddProjectDialog';
import { CommandPaletteDialog } from './CommandPaletteDialog';
import { HomeView } from './HomeView';
import { NewBotDialog } from './NewBotDialog';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { type Dialog, getOverlaysActions } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

function createHomeShell(clearInbox: boolean): TestShell {
  const backend = new FakeBackend({
    now: () => new Date('2026-11-23T10:00:00.000Z'),
  });
  backend.addSession({ id: 's-wt5', title: 'wt-5-connectors' });
  backend.addSession({ id: 's-acl', title: 'AgentCatalog 权限审查' });
  if (clearInbox) {
    for (const item of backend.inbox) {
      item.state = 'resolved';
    }
  }
  return createTestShell(backend);
}

function HomeHarness({
  clearInbox = false,
  dialog = null,
  locale = 'zh-CN',
  loadingOverride = false,
  emptyBotsOverride = false,
  emptyProjectsOverride = false,
}: {
  clearInbox?: boolean;
  dialog?: Dialog;
  locale?: 'zh-CN' | 'en';
  loadingOverride?: boolean;
  emptyBotsOverride?: boolean;
  emptyProjectsOverride?: boolean;
}) {
  const [shell] = useState(() => createHomeShell(clearInbox));

  useEffect(() => {
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
    getPrefsActions().setLocale(locale);
    getOverlaysActions().openDialog(dialog);
    return () => {
      getOverlaysActions().openDialog(null);
    };
  }, [dialog, locale]);

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      <TooltipProvider>
        <div className="flex h-[760px] w-full flex-col bg-background">
          <HomeView
            explicitNew
            loadingOverride={loadingOverride}
            emptyBotsOverride={emptyBotsOverride}
            emptyProjectsOverride={emptyProjectsOverride}
          />
          <CommandPaletteDialog />
          <NewBotDialog />
          <AddProjectDialog />
        </div>
      </TooltipProvider>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'Home/HomeView',
  component: HomeHarness,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof HomeHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const AllCaughtUp: Story = {
  args: { clearInbox: true },
};

export const EnglishLocale: Story = {
  args: { locale: 'en' },
};

export const CommandPaletteOpen: Story = {
  args: { dialog: 'palette' },
};

export const NewBotDialogOpen: Story = {
  args: { dialog: 'new-bot' },
};

export const AddProjectDialogOpen: Story = {
  args: { dialog: 'add-project' },
};

export const ColdStartZeroBotsAndProjects: Story = {
  args: { emptyBotsOverride: true, emptyProjectsOverride: true },
};

export const Hydrating: Story = {
  args: { loadingOverride: true },
};
