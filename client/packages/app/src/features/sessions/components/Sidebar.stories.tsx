import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import { fn } from 'storybook/test';

import { useWorkbenchWorktreesStore } from '../model/workbench-worktrees';

import { Sidebar } from './Sidebar';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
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
    backend.workbench.bots = [];
    backend.workbench.projects = [];
    backend.workbench.inbox = [];
    return createTestShell(backend);
  }

  const acl = backend.createSession({
    id: 's-acl',
    title: 'AgentCatalog 权限审查',
  });
  backend.workbench.setSessionMeta({
    sessionId: acl.id,
    botId: 'dev-lead',
    projectId: 'ello',
    branch: 'master',
    pinned: true,
    unread: true,
    muted: false,
    archived: false,
    ctxTokens: 52.8,
    ctxPrevTokens: 47.5,
  });

  const wt5 = backend.createSession({
    id: 's-wt5',
    title: 'wt-5-connectors',
  });
  backend.workbench.setSessionMeta({
    sessionId: wt5.id,
    botId: 'dev-lead',
    projectId: 'ello',
    branch: 'refactor/5-connectors',
    pr: '#128',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    ctxTokens: 186.4,
    ctxPrevTokens: 181.2,
  });

  if (options?.overflow) {
    for (let idx = 1; idx <= 6; idx += 1) {
      const s = backend.createSession({
        id: `s-overflow-${idx}`,
        title: `enterprise-multi-repo-orchestration-worktree-sync-check-${idx}`,
      });
      backend.workbench.setSessionMeta({
        sessionId: s.id,
        botId: 'dev-lead',
        projectId: 'ello',
        branch: `feat/long-branch-name-overflow-${idx}`,
        pinned: false,
        unread: idx % 2 === 0,
        muted: false,
        archived: false,
        ctxTokens: 90,
        ctxPrevTokens: 80,
      });
    }
  }

  if (options?.clearInbox) {
    for (const item of backend.workbench.inbox) {
      item.state = 'done';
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
