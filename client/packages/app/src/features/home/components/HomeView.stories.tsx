import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';

import { AddProjectDialog } from './AddProjectDialog';
import { CommandPaletteDialog } from './CommandPaletteDialog';
import { HomeView } from './HomeView';
import { NewBotDialog } from './NewBotDialog';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsState } from '@/store/prefs';
import { getUiState, type Dialog } from '@/store/ui';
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
  backend.createSession({ id: 's-wt5', title: 'wt-5-connectors' });
  backend.createSession({ id: 's-acl', title: 'AgentCatalog 权限审查' });
  if (clearInbox) {
    for (const item of backend.workbench.inbox) {
      item.state = 'done';
    }
  }
  return createTestShell(backend);
}

function HomeHarness({
  clearInbox = false,
  dialog = null,
  locale = 'zh-CN',
}: {
  clearInbox?: boolean;
  dialog?: Dialog;
  locale?: 'zh-CN' | 'en';
}) {
  const [shell] = useState(() => createHomeShell(clearInbox));

  useEffect(() => {
    getPrefsState().saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });
    getPrefsState().setLocale(locale);
    getUiState().openDialog(dialog);
    return () => {
      getUiState().openDialog(null);
    };
  }, [dialog, locale]);

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      <TooltipProvider>
        <div className="flex h-[760px] w-full flex-col bg-background">
          <HomeView />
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
