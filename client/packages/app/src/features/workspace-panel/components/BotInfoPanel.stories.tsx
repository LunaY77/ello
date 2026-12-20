import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect, useState } from 'react';

import { BotInfoPanel } from './BotInfoPanel';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { patchWorkbenchState, type InspectorTab } from '@/store/workbench';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function BotInfoPanelStoryHost({
  mode = 'home',
  drillMemory = false,
  running = false,
}: {
  mode?: InspectorTab;
  drillMemory?: boolean;
  running?: boolean;
}) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    if (running) {
      backend.inbox = [];
      backend.workItems = [];
      const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      if (devLead) {
        devLead.runtime_summary.active_run_count = 1;
        devLead.runtime_summary.pending_inbox_count = 0;
      }
    }
    if (drillMemory) {
      backend.inbox.push({
        id: 'inb_story_cand_1',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: null,
        kind: 'memory_candidate',
        state: 'pending',
        title:
          'Prefer concise Chinese status reports with technical identifiers preserved',
        summary: 'Lead with conclusions and link modified files.',
        payload: {
          topic: 'reporting-style',
          type: 'user',
          description: 'Concise Chinese status reports',
          body: 'Always lead with conclusions and preserve English code identifiers.',
        },
        revision: 1,
        created_at: '2026-12-20T01:00:00.000Z',
      });
    }
    return createTestShell(backend);
  });

  useLayoutEffect(() => {
    patchWorkbenchState({
      botDrill: drillMemory ? 'memory' : null,
      selectedInboxId: null,
      selectedItemId: null,
    });
  }, [drillMemory]);

  return (
    <TooltipProvider>
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <div className="h-[620px] w-[360px] overflow-hidden rounded-lg border border-border bg-card">
          <BotInfoPanel botId={SEED_BOT_IDS.devLead} mode={mode} />
        </div>
      </ConnectionProvider>
    </TooltipProvider>
  );
}

const meta: Meta<typeof BotInfoPanelStoryHost> = {
  title: 'Features/WorkspacePanel/BotInfoPanel',
  component: BotInfoPanelStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof BotInfoPanelStoryHost>;

export const HomeRunningOverview: Story = {
  args: {
    mode: 'home',
    running: true,
  },
};

export const SettingsOverview: Story = {
  args: {
    mode: 'settings',
  },
};

export const MemoryInspectorDrill: Story = {
  args: {
    mode: 'settings',
    drillMemory: true,
  },
};
