import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect, useState } from 'react';

import { SoulCard } from './SoulCard';

import { ConnectionProvider } from '@/features/connection';
import { patchWorkbenchState } from '@/store/workbench';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function SoulCardStoryHost({
  empty = false,
  mode = 'read',
  standalone = false,
  popout = false,
  widthPx = 420,
}: {
  empty?: boolean;
  mode?: 'read' | 'edit';
  standalone?: boolean;
  popout?: boolean;
  widthPx?: number;
}) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    if (empty) {
      backend.souls[SEED_BOT_IDS.devLead] = '';
    }
    return createTestShell(backend);
  });

  useLayoutEffect(() => {
    patchWorkbenchState({ soulMode: mode });
  }, [mode]);

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      <div
        style={{ width: `${String(widthPx)}px` }}
        className="h-[520px] max-w-full bg-sidebar p-3"
      >
        <SoulCard
          botId={SEED_BOT_IDS.devLead}
          standalone={standalone}
          popout={popout}
          onPopout={popout ? () => undefined : undefined}
        />
      </div>
    </ConnectionProvider>
  );
}

const meta: Meta<typeof SoulCardStoryHost> = {
  title: 'Features/WorkspacePanel/SoulCard',
  component: SoulCardStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof SoulCardStoryHost>;

export const ReadMode: Story = {
  args: {
    mode: 'read',
    popout: true,
  },
};

export const EditMode: Story = {
  args: {
    mode: 'edit',
    popout: true,
  },
};

export const StandaloneTab: Story = {
  args: {
    mode: 'read',
    standalone: true,
  },
};

export const EmptySoul: Story = {
  args: {
    empty: true,
    mode: 'read',
  },
};

export const NarrowRightPanel320: Story = {
  args: {
    mode: 'read',
    popout: true,
    widthPx: 320,
  },
};
