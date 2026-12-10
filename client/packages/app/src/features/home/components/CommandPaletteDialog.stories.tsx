import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { fn } from 'storybook/test';

import { CommandPaletteDialog } from './CommandPaletteDialog';

import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import {
  FakeBackend,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
} from '@/testing/fake-backend';
import {
  createTestShell,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

function createPaletteShell(options?: { manySessions?: boolean }): TestShell {
  const backend = new FakeBackend({
    now: () => new Date('2026-11-23T10:00:00.000Z'),
  });

  backend.addSession({
    id: 's-needs-you',
    bot_id: SEED_BOT_IDS.devLead,
    bot_handle: 'dev-lead',
    project_id: SEED_PROJECT_IDS.ello,
    title: '确认生产集群灰度发布窗口',
    active_run: {
      id: 'r'.repeat(32),
      status: 'waiting_for_user',
      started_at: '2026-11-23T09:58:00.000Z',
    },
  });

  if (options?.manySessions) {
    for (let i = 1; i <= 200; i += 1) {
      backend.addSession({
        id: `s-hist-${i}`,
        bot_id: SEED_BOT_IDS.devLead,
        bot_handle: 'dev-lead',
        project_id: SEED_PROJECT_IDS.ello,
        title: `历史会话归档检索样本 #${i} — enterprise-multi-repo-orchestration`,
        archived_at: i % 3 === 0 ? '2026-11-20T08:00:00.000Z' : null,
      });
    }
  }

  return createTestShell(backend);
}

function PaletteHarness({
  manySessions = false,
  locale = 'zh-CN',
}: {
  manySessions?: boolean;
  locale?: 'zh-CN' | 'en';
}) {
  const [shell] = useState(() => createPaletteShell({ manySessions }));

  useEffect(() => {
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
    getPrefsActions().setLocale(locale);
  }, [locale]);

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      <div className="min-h-[520px] bg-background p-6">
        <CommandPaletteDialog
          openOverride
          disablePortal
          onCloseOverride={fn()}
        />
      </div>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'Home/CommandPaletteDialog',
  component: PaletteHarness,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof PaletteHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const EnglishLocale: Story = {
  args: { locale: 'en' },
};

export const WorstCase200SessionsWithArchived: Story = {
  args: { manySessions: true },
};
