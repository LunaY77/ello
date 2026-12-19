import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { PromptContextTab } from './PromptContextTab';

import { ConnectionProvider } from '@/features/connection';
import {
  FakeBackend,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
} from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

interface StoryHostProps {
  widthPx?: number;
  mode?: 'session' | 'bot';
  emptyGlobalRules?: boolean;
  longUnbrokenLine?: boolean;
  runningOverride?: boolean;
  initialExpandedIds?: readonly string[];
  initialEditingId?: string | null;
}

function PromptContextTabStoryHost({
  widthPx = 472,
  mode = 'session',
  emptyGlobalRules = false,
  longUnbrokenLine = false,
  runningOverride = false,
  initialExpandedIds,
  initialEditingId = null,
}: StoryHostProps) {
  const [setup] = useState(() => {
    const backend = new FakeBackend();
    backend.souls[SEED_BOT_IDS.devLead] = [
      '# lead — 工程总控与交付协调者',
      '你是 Ello 团队的工程总控（lead），负责需求拆解、契约对齐与并行交付。',
      '',
      '## 协作原则',
      '- 前后端并行前先锁定接口契约，避免返工。',
      '- 交付前经独立 Reviewer 核验并附清晰结论。',
    ].join('\n');
    if (emptyGlobalRules) {
      backend.globalRulesContent = '';
      backend.globalRulesExists = false;
    }
    if (longUnbrokenLine) {
      backend.souls[SEED_BOT_IDS.devLead] = [
        '# lead — 工程总控与交付协调者',
        'Workspace root: /Users/alandchen/Documents/Code/ello/worktrees/288-prompt-context-tab/client/packages/app/src/features/workspace-panel/components/PromptContextTab.tsx',
        '',
        '## 协作原则',
        '- 前后端并行前先锁定接口契约，避免返工。',
        '- 420px 窄分栏下任何超长路径与等宽原文都必须自动折行、零横向滚动条。',
      ].join('\n');
    }
    const session =
      mode === 'session'
        ? backend.addSession({
            title: '权限边界审查',
            bot_id: SEED_BOT_IDS.devLead,
            project_id: SEED_PROJECT_IDS.ello,
            harness_id: 'agy',
            context: {
              tokens: 18_400,
              prev_tokens: 16_200,
              window: 1_000_000,
              breakdown: {
                precision: 'exact',
                system_prompt: 2_560,
                skills: 680,
                memory_files: 960,
                system_tools: 6_800,
                messages: 7_400,
                autocompact_buffer: 0,
                free_space: 981_600,
              },
            },
          })
        : null;
    return {
      shell: createTestShell(backend),
      sessionId: session?.id ?? null,
    };
  });

  return (
    <ConnectionProvider
      credentials={setup.shell.credentials}
      shellOptions={setup.shell.shellOptions}
    >
      <div
        style={{ width: `${String(widthPx)}px` }}
        className="h-[780px] max-w-full overflow-hidden border border-border bg-background"
      >
        <PromptContextTab
          botId={SEED_BOT_IDS.devLead}
          sessionId={setup.sessionId}
          runningOverride={runningOverride}
          initialExpandedIds={initialExpandedIds}
          initialEditingId={initialEditingId}
        />
      </div>
    </ConnectionProvider>
  );
}

const meta: Meta<typeof PromptContextTabStoryHost> = {
  title: 'Features/WorkspacePanel/PromptContextTab',
  component: PromptContextTabStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof PromptContextTabStoryHost>;

/** 折叠总览态（472px 原生右侧分屏，4 档单色灰阶比例条 + 7 层折叠列表）。 */
export const CollapsedOverview: Story = {
  args: {
    widthPx: 472,
    mode: 'session',
  },
};

/** 展开只读原文（宿主环境）+ 原地编辑态（SOUL.md）。 */
export const ExpandedAndInlineEdit: Story = {
  args: {
    widthPx: 472,
    mode: 'session',
    initialExpandedIds: ['runtime', 'soul'],
    initialEditingId: 'soul',
  },
};

/** 空全局规则可创建 + Bot 无会话预览态（对话历史 = 0）。 */
export const EmptyGlobalRulesCreatable: Story = {
  args: {
    widthPx: 472,
    mode: 'bot',
    emptyGlobalRules: true,
    initialExpandedIds: ['global_rules'],
  },
};

/** 420px 窄分栏极端态（超长路径折行、零裁切、零横向溢出）。 */
export const NarrowPane420: Story = {
  args: {
    widthPx: 420,
    mode: 'session',
    longUnbrokenLine: true,
    initialExpandedIds: ['runtime', 'soul'],
  },
};
