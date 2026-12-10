import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import { fn } from 'storybook/test';

import { useBotGroupsStore } from '../model/bot-groups';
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
  withGroups?: boolean;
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

  if (options?.withGroups) {
    backend.seedBotGroup({
      id: 'group-eng',
      name: 'Engineering Core',
      member_bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.dailyBrief],
    });
    backend.seedBotGroupMessages('group-eng', [
      {
        id: 'gm-seed-1',
        group_id: 'group-eng',
        sender_kind: 'bot',
        sender_bot_id: SEED_BOT_IDS.devLead,
        sender_name: 'Dev Lead',
        content: 'PR #86 左侧栏三层对齐已就绪',
        reply_policy: null,
        mentioned_bot_ids: [],
        status: 'completed',
        error_message: null,
        created_at: '2026-11-23T09:56:00.000Z',
      },
    ]);
    backend.seedBotGroup({
      id: 'group-release',
      name: 'Release Squad',
      member_bot_ids: [
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.dailyBrief,
        SEED_BOT_IDS.qaWatch,
      ],
    });
  }

  backend.addSession({
    id: 'home-dev-lead',
    bot_id: SEED_BOT_IDS.devLead,
    bot_handle: 'dev-lead',
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'home',
    title: '',
    unread_count: 0,
  });

  backend.addSession({
    id: 'home-daily-brief',
    bot_id: SEED_BOT_IDS.dailyBrief,
    bot_handle: 'daily-brief',
    project_id: SEED_PROJECT_IDS.ello,
    session_kind: 'home',
    title: '',
    unread_count: 0,
  });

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
        bot_handle: 'dev-lead',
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
  withFoldersAndPins = true,
  loadingOverride = false,
  errorOverride = null,
  width = 252,
  locale = 'zh-CN',
  defaultAddMenuOpen = false,
}: {
  route?: string;
  empty?: boolean;
  overflow?: boolean;
  withFoldersAndPins?: boolean;
  loadingOverride?: boolean;
  errorOverride?: string | null;
  width?: number;
  locale?: 'zh-CN' | 'en';
  defaultAddMenuOpen?: boolean;
}) {
  const [shell] = useState(() =>
    createSeededShell({
      empty,
      overflow,
      withGroups: withFoldersAndPins && !empty,
    }),
  );
  const navigate = useNavigate();

  useEffect(() => {
    useBotGroupsStore.getState().reset();
    useWorkbenchWorktreesStore.getState().reset();
    const prefs = getPrefsActions();
    prefs.saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });
    prefs.setLocale(locale);
    prefs.setSidebarSort('recent');
    prefs.setPinnedBotIds([]);
    if (withFoldersAndPins && !empty) {
      prefs.setCollapsedGroupIds(['group-release']);
    } else {
      prefs.setCollapsedGroupIds([]);
    }
  }, [empty, locale, withFoldersAndPins]);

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
  args: { route: '/s/s-wt5' },
};

export const HomeSelectedExpanded: Story = {
  args: { route: '/s/home-dev-lead' },
};

export const Narrow216pxWithFolders: Story = {
  args: { route: '/s/home-dev-lead', width: 216 },
};

export const GroupRoomActive: Story = {
  args: { route: '/g/group-eng', width: 262 },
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

export const Loading: Story = {
  args: { loadingOverride: true },
};

export const Error: Story = {
  args: { errorOverride: '无法连接到本地控制面服务（127.0.0.1:8765）' },
};

export const Empty: Story = {
  args: { empty: true, withFoldersAndPins: false },
};
