import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import { fn } from 'storybook/test';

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

function createSeededShell(options?: { clearInbox?: boolean }): TestShell {
  const backend = new FakeBackend({
    now: () => new Date('2026-11-23T10:00:00.000Z'),
  });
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

  const tok = backend.createSession({
    id: 's-tok',
    title: '设计系统 Token 整理',
  });
  backend.workbench.setSessionMeta({
    sessionId: tok.id,
    botId: 'dev-lead',
    projectId: 'ello-web',
    branch: 'main',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    ctxTokens: 63.2,
    ctxPrevTokens: 61.0,
  });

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
  locale = 'zh-CN',
}: {
  route?: string;
  clearInbox?: boolean;
  locale?: 'zh-CN' | 'en';
}) {
  const [shell] = useState(() => createSeededShell({ clearInbox }));
  const navigate = useNavigate();

  useEffect(() => {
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
        <div className="h-[720px] w-[280px] overflow-hidden border border-border">
          <Sidebar onCollapse={fn()} />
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

export const SynchronizedActiveHighlight: Story = {
  args: { route: '/s/s-wt5' },
};

export const InboxAllCaughtUp: Story = {
  args: { clearInbox: true },
};

export const EnglishLocale: Story = {
  args: { locale: 'en', route: '/s/s-acl' },
};
