import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect, useState, type ReactNode } from 'react';

import { AutomationsView } from './AutomationsView';
import { NewAutomationDialog } from './NewAutomationDialog';

import { ConnectionProvider } from '@/features/connection';
import { getOverlaysActions } from '@/store/overlays';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

function EmptyAutomationsBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    backend.automations = [];
    return createTestShell(backend);
  });
  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}

function OpenNewDialog({ children }: { children: ReactNode }) {
  useLayoutEffect(() => {
    getOverlaysActions().openDialog('new-automation');
    return () => {
      getOverlaysActions().openDialog(null);
    };
  }, []);
  return children;
}

const meta = {
  title: 'Automations/AutomationsView',
  component: AutomationsView,
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="h-[560px] w-full bg-background">
        <Story />
        <NewAutomationDialog />
      </div>
    ),
  ],
} satisfies Meta<typeof AutomationsView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  decorators: [
    (Story) => (
      <EmptyAutomationsBoundary>
        <Story />
      </EmptyAutomationsBoundary>
    ),
  ],
};

function WithOnceWaitsBoundary({ children }: { children: ReactNode }) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? 'bot_lead';
    backend.automations.push({
      id: 'auto_wait_pr_demo',
      name: '监听 PR #343 CI 检查',
      bot_id: botId,
      project_id: null,
      worktree_id: null,
      trigger_kind: 'event',
      schedule_expr: 'github.pr_checks_finished',
      timezone: 'Asia/Shanghai',
      prompt: '检查 PR #343 状态',
      enabled: true,
      precheck_cmd: null,
      precheck_timeout_s: 30,
      overlap_policy: 'skip',
      delivery_policy: 'on_non_empty',
      target_connector_id: null,
      target_peer_id: null,
      last_run_id: null,
      last_status: 'idle',
      next_fire_at: null,
      revision: 1,
      once: true,
      deadline_at: '2026-12-31T10:00:00.000Z',
      work_item_id: 'witem_343',
      created_at: '2026-12-30T01:00:00.000Z',
      updated_at: '2026-12-30T01:00:00.000Z',
    });
    const testShell = createTestShell(backend);
    const originalFetch = testShell.shellOptions.fetch;
    let activeWaits = [
      {
        id: 'wait_story_482',
        wait_kind: 'external_event',
        match_ref_id: 'LunaY77/ello#482',
        target_bot_id: botId,
        target_session_id: 'sess_story_482',
        prompt_note: 'CI 状态变更或新增评审评论',
        state: 'active',
        deadline_at: new Date(Date.now() + 108 * 60 * 1000).toISOString(),
        work_item_id: null,
        created_at: '2026-12-30T02:00:00.000Z',
        resolved_at: null,
      },
    ];
    testShell.shellOptions.fetch = async (input, init) => {
      const rawUrl =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const url = new URL(rawUrl);
      const method = (init?.method ?? 'GET').toUpperCase();
      if (method === 'GET' && url.pathname === '/v1/waits') {
        return new Response(JSON.stringify({ ok: true, items: activeWaits }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (
        method === 'POST' &&
        url.pathname === '/v1/waits/wait_story_482/cancel'
      ) {
        activeWaits = [];
        return new Response(
          JSON.stringify({
            ok: true,
            wait: {
              id: 'wait_story_482',
              wait_kind: 'external_event',
              match_ref_id: 'LunaY77/ello#482',
              target_bot_id: botId,
              target_session_id: 'sess_story_482',
              prompt_note: 'CI 状态变更或新增评审评论',
              state: 'cancelled',
              created_at: '2026-12-30T02:00:00.000Z',
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (!originalFetch) throw new Error('fetch unavailable');
      return originalFetch(input, init);
    };
    return testShell;
  });
  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}

export const NewDialogOpen: Story = {
  decorators: [
    (Story) => (
      <OpenNewDialog>
        <Story />
      </OpenNewDialog>
    ),
  ],
};

export const WithOnceWaits: Story = {
  decorators: [
    (Story) => (
      <WithOnceWaitsBoundary>
        <Story />
      </WithOnceWaitsBoundary>
    ),
  ],
};
