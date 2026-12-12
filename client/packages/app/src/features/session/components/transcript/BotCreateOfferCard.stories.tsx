import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';

import type { BotCreateOfferStep } from '../../model/step-types';

import { BotCreateOfferCard } from './BotCreateOfferCard';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

function createBaseStep(
  overrides: Partial<BotCreateOfferStep> = {},
): BotCreateOfferStep {
  return {
    kind: 'bot.create_offer',
    key: 'r:10',
    turn: false,
    offerId: 'offer_rel_01',
    proposerBotId: 'bot_lead',
    proposerBotName: 'lead',
    status: 'pending',
    createdBotId: null,
    createdBotName: null,
    createdBotAvatarRef: null,
    offeredAt: '2026-12-12T10:00:00Z',
    proposal: {
      name: 'release-guard',
      role: '发版前核验构建、变更日志与高危依赖',
      avatar_ref: 'preset:shiba',
      initial_soul:
        '负责 Ello 每次发版前的质量闸门：核对 CI 状态、汇总 PR 变更日志、检查高危依赖与构建产物。发现阻断项直接列出文件路径和修复建议，未经确认不执行发版推送。',
      default_harness_id: 'claude',
      default_model: 'claude-sonnet-4-5',
      default_effort: 'high',
      default_fast: false,
      default_permission_mode: 'accept_edits',
      project_ids: ['ello'],
      tools_config: { web: true, browser: false, terminal: true },
      connector_ids: [],
    },
    ...overrides,
  };
}

function createOfferShell(seedConflictBot = false): TestShell {
  const backend = new FakeBackend({
    now: () => new Date('2026-12-12T10:00:00.000Z'),
  });
  if (seedConflictBot) {
    const first = backend.bots[0];
    if (first) first.name = 'release-guard';
  }
  return createTestShell(backend);
}

function OfferCardStoryHarness({
  theme = 'dark',
  locale = 'zh-CN',
  step,
  defaultSoulOpen = false,
  seedConflictBot = false,
}: {
  theme?: 'dark' | 'light';
  locale?: 'zh-CN' | 'en';
  step: BotCreateOfferStep;
  defaultSoulOpen?: boolean;
  seedConflictBot?: boolean;
}) {
  const [shell] = useState(() => createOfferShell(seedConflictBot));

  useEffect(() => {
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
    getPrefsActions().setLocale(locale);
    getPrefsActions().setTheme(theme);
  }, [locale, theme]);

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      <TooltipProvider>
        <div className="min-h-[320px] w-full bg-background p-8">
          <div className="mx-auto flex w-full max-w-[736px] flex-col gap-3">
            <p className="text-[13.5px] leading-[1.65] text-foreground">
              {locale === 'zh-CN'
                ? '好的，我起草了一位专职发版守门的 Bot 配置，确认后即可直接创建，或先点「编辑…」调整参数：'
                : 'I drafted a dedicated release-gate Bot below. Create it directly or click Edit… to adjust anything first:'}
            </p>
            <BotCreateOfferCard
              step={step}
              sessionId="sess-story-offer"
              defaultSoulOpen={defaultSoulOpen}
            />
          </div>
        </div>
      </TooltipProvider>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'Session/Transcript/BotCreateOfferCard',
  component: OfferCardStoryHarness,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof OfferCardStoryHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const PendingDark: Story = {
  args: { theme: 'dark', step: createBaseStep() },
};

export const PendingLight: Story = {
  args: { theme: 'light', step: createBaseStep() },
};

export const PendingSoulExpanded: Story = {
  args: { theme: 'dark', step: createBaseStep(), defaultSoulOpen: true },
};

export const NameConflict: Story = {
  args: {
    theme: 'dark',
    step: createBaseStep(),
    seedConflictBot: true,
  },
};

export const CreatedReceipt: Story = {
  args: {
    theme: 'dark',
    step: createBaseStep({
      status: 'created',
      createdBotId: 'bot-dev-lead',
      createdBotName: 'release-guard',
      createdBotAvatarRef: 'preset:shiba',
    }),
  },
};

export const DismissedWithUndo: Story = {
  args: {
    theme: 'dark',
    step: createBaseStep({ status: 'dismissed' }),
  },
};
