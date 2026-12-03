import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import { fn } from 'storybook/test';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsState } from '@/store/prefs';
import {
  FakeBackend,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-backend';
import {
  createTestShell,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

function createSeededShell(options?: {
  clearInbox?: boolean;
  empty?: boolean;
  overflow?: boolean;
}): TestShell {
  const backend = new FakeBackend({
    now: () => new Date('2026-11-23T10:00:00.000Z'),
  });

  if (options?.empty) {
    backend.bots = [];
    backend.projects = [];
    backend.worktrees = [];
    backend.inbox = [];
    return createTestShell(backend);
  }

  backend.addSession({
    id: 's-acl',
    bot_id: SEED_BOT_IDS.devLead,
    bot_handle: 'dev-lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloMain,
    branch: 'master',
    title: 'AgentCatalog 权限审查',
    pinned: true,
    unread_count: 1,
  });

  backend.addSession({
    id: 's-wt5',
    bot_id: SEED_BOT_IDS.devLead,
    bot_handle: 'dev-lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloConnectors,
    branch: 'refactor/5-connectors',
    title: 'wt-5-connectors',
    pinned: false,
    unread_count: 0,
  });

  if (options?.overflow) {
    for (let idx = 1; idx <= 6; idx += 1) {
      backend.addSession({
        id: `s-overflow-${idx}`,
        bot_id: SEED_BOT_IDS.devLead,
        bot_handle: 'dev-lead',
        project_id: SEED_PROJECT_IDS.ello,
        worktree_id: SEED_WORKTREE_IDS.elloMain,
        branch: `feat/long-branch-name-overflow-${idx}`,
        title: `enterprise-multi-repo-orchestration-worktree-sync-check-${idx}`,
        unread_count: idx % 2 === 0 ? 1 : 0,
      });
    }
  }

  if (options?.clearInbox) {
    for (const item of backend.inbox) {
      item.state = 'resolved';
    }
  }
  return createTestShell(backend);
}

function SidebarHarness({
  route = '/',
  clearInbox = false,
  empty = false,
  overflow = false,
  loadingOverride = false,
  errorOverride = null,
  width = 280,
  locale = 'zh-CN',
}: {
  route?: string;
  clearInbox?: boolean;
  empty?: boolean;
  overflow?: boolean;
  loadingOverride?: boolean;
  errorOverride?: string | null;
  width?: number;
  locale?: 'zh-CN' | 'en';
}) {
  const [shell] = useState(() =>
    createSeededShell({ clearInbox, empty, overflow }),
  );
  const navigate = useNavigate();

  useEffect(() => {
    useWorkbenchWorktreesStore.getState().reset();
    getPrefsState().saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });
    getPrefsState().setLocale(locale);
  }, [locale]);

  useEffect(() => {
    void navigate(route, { replace: true });
  }, [navigate, route]);

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      <TooltipProvider>
        <div
          style={{ width: `${width}px` }}
          className="h-[720px] overflow-hidden border border-border"
        >
          <Sidebar
            onCollapse={fn()}
            loadingOverride={loadingOverride}
            errorOverride={errorOverride}
          />
        </div>
      </TooltipProvider>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'Sessions/Sidebar',
  component: SidebarHarness,
  parameters: { layout: 'centered' },
} satisfies Meta<typeof SidebarHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  args: { empty: true },
};

export const Loading: Story = {
  args: { loadingOverride: true },
};

export const Error: Story = {
  args: {
    errorOverride: '无法连接本地控制面，请确认 ello serve 正在运行。',
  },
};

export const Overflow: Story = {
  args: { overflow: true, width: 224, route: '/s/s-wt5' },
};

export const EnglishLocale: Story = {
  args: { locale: 'en', route: '/s/s-acl' },
};
