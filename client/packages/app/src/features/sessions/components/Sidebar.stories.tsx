import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import { fn } from 'storybook/test';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-seed';
import {
  createTestShell,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

function createSeededShell(options?: {
  empty?: boolean;
  overflow?: boolean;
  withFolders?: boolean;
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

  if (options?.withFolders) {
    backend.seedBotFolder({
      id: 'bfld_core',
      name: '研发主力',
      position: 0,
      bot_ids: [SEED_BOT_IDS.devLead],
    });
    backend.seedBotFolder({
      id: 'bfld_course',
      name: '课程助教与学术评审组',
      position: 1,
      bot_ids: [SEED_BOT_IDS.dailyBrief, SEED_BOT_IDS.researcher],
    });
    backend.seedBotFolder({
      id: 'bfld_ops',
      name: '运维巡检',
      position: 2,
      bot_ids: [SEED_BOT_IDS.qaWatch],
    });
  }

  backend.addSession({
    id: 'home-dev-lead',
    bot_id: SEED_BOT_IDS.devLead,
    bot_name: 'Dev Lead',
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'home',
    title: '',
    unread_count: 0,
  });

  backend.addSession({
    id: 'home-daily-brief',
    bot_id: SEED_BOT_IDS.dailyBrief,
    bot_name: 'Daily Brief',
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'home',
    title: '',
    unread_count: 2,
  });

  backend.addSession({
    id: 's-acl',
    bot_id: SEED_BOT_IDS.devLead,
    bot_name: 'Dev Lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloMain,
    branch: 'master',
    title: 'AgentCatalog 权限审查',
    pinned: true,
    unread_count: 1,
  });

  backend.addSession({
    id: 's-wt5',
    bot_id: SEED_BOT_IDS.dailyBrief,
    bot_name: 'Daily Brief',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloConnectors,
    branch: 'refactor/5-connectors',
    title: '等待审批确认',
    active_run: {
      id: 'w'.repeat(32),
      status: 'waiting_for_user',
      started_at: '2026-11-23T09:58:00.000Z',
    },
  });

  if (options?.overflow) {
    for (let idx = 1; idx <= 8; idx += 1) {
      backend.addSession({
        id: `s-overflow-${idx}`,
        bot_id: SEED_BOT_IDS.devLead,
        bot_name: 'Dev Lead',
        project_id: SEED_PROJECT_IDS.ello,
        worktree_id: SEED_WORKTREE_IDS.elloMain,
        branch: `feat/long-branch-name-overflow-${idx}`,
        title: `enterprise-multi-repo-orchestration-worktree-sync-check-${idx}`,
        unread_count: idx % 2 === 0 ? 12 : 0,
      });
    }
  }

  return createTestShell(backend);
}

function SidebarHarness({
  route = '/',
  empty = false,
  overflow = false,
  withFolders = true,
  pinnedIds = [],
  loadingOverride = false,
  errorOverride = null,
  width = 252,
  locale = 'zh-CN',
  defaultAddMenuOpen = false,
  defaultCreatingFolder = false,
}: {
  route?: string;
  empty?: boolean;
  overflow?: boolean;
  withFolders?: boolean;
  pinnedIds?: string[];
  loadingOverride?: boolean;
  errorOverride?: string | null;
  width?: number;
  locale?: 'zh-CN' | 'en';
  defaultAddMenuOpen?: boolean;
  defaultCreatingFolder?: boolean;
}) {
  const [shell] = useState(() =>
    createSeededShell({
      empty,
      overflow,
      withFolders: withFolders && !empty,
    }),
  );
  const navigate = useNavigate();

  useEffect(() => {
    useWorkbenchWorktreesStore.getState().reset();
    const prefs = getPrefsActions();
    prefs.saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });
    prefs.setLocale(locale);
    prefs.setSidebarSort('recent');
    prefs.setPinnedBotIds(pinnedIds);
    if (withFolders && !empty) {
      prefs.setCollapsedFolderIds(['bfld_course', 'bfld_ops']);
    } else {
      prefs.setCollapsedFolderIds([]);
    }
  }, [empty, locale, pinnedIds, withFolders]);

  useEffect(() => {
    void navigate(route, { replace: true });
  }, [navigate, route]);

  return (
    <TooltipProvider>
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <div className="h-[640px] bg-sidebar" style={{ width: `${width}px` }}>
          <Sidebar
            onNavigate={fn()}
            loadingOverride={loadingOverride}
            errorOverride={errorOverride}
            defaultAddMenuOpen={defaultAddMenuOpen}
            defaultCreatingFolder={defaultCreatingFolder}
          />
        </div>
      </ConnectionProvider>
    </TooltipProvider>
  );
}

const meta = {
  title: 'Sessions/Sidebar',
  component: SidebarHarness,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof SidebarHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  args: { route: '/s/home-dev-lead' },
};

export const Narrow216pxWithFolders: Story = {
  args: { route: '/s/home-dev-lead', width: 216 },
};

export const InlineCreateNarrow216px: Story = {
  args: {
    route: '/s/home-dev-lead',
    width: 216,
    defaultCreatingFolder: true,
  },
};

export const AllPinnedInFolderHint: Story = {
  args: {
    route: '/s/home-dev-lead',
    pinnedIds: [SEED_BOT_IDS.devLead],
  },
};

export const AddMenuOpen: Story = {
  args: { route: '/s/home-dev-lead', width: 216, defaultAddMenuOpen: true },
};

export const EnglishLocale: Story = {
  args: { route: '/s/s-acl', locale: 'en' },
};

export const WorstCaseNarrow200pxOverflow: Story = {
  args: { route: '/s/s-acl', overflow: true, width: 200 },
};

export const Empty: Story = {
  args: { empty: true },
};

export const Loading: Story = {
  args: { loadingOverride: true },
};

export const Error: Story = {
  args: { errorOverride: '无法连接到本地控制面服务（127.0.0.1:8765）' },
};
