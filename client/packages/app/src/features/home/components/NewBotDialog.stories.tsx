import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';

import type { BotTemplateKey } from '../model/bot-templates';

import type { NewBotPopoverId } from './new-bot-copy';
import { NewBotDialog } from './NewBotDialog';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import type { NewBotOfferDraft } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  TEST_BASE_URL,
  type TestShell,
} from '@/testing/RenderWithProviders';

const SAMPLE_OFFER_DRAFT: NewBotOfferDraft = {
  sessionId: 'sess-story-offer',
  offerId: 'offer_rel_01',
  proposerBotId: 'bot_lead',
  proposerBotName: 'lead',
  proposal: {
    name: 'release-guard',
    role: '发版前核验构建、变更日志与高危依赖',
    avatar_ref: 'preset:shiba',
    initial_soul:
      '负责 Ello 每次发版前的质量闸门：核对 CI 状态、汇总 PR 变更日志、检查高危依赖与构建产物。未经确认不执行发版推送。',
    default_harness_id: 'claude',
    default_model: 'claude-sonnet-4-5',
    default_effort: 'high',
    default_fast: false,
    default_permission_mode: 'accept_edits',
    project_ids: ['proj-ello'],
    tools_config: { web: true, browser: false, terminal: true },
    connector_ids: [],
  },
};

function createDialogShell(): TestShell {
  const backend = new FakeBackend({
    now: () => new Date('2026-12-12T10:00:00.000Z'),
  });
  return createTestShell(backend);
}

function NewBotDialogStoryHarness({
  theme = 'dark',
  locale = 'zh-CN',
  initialTemplate,
  initialPopover = null,
  proposal = null,
  initialNameError = null,
}: {
  theme?: 'dark' | 'light';
  locale?: 'zh-CN' | 'en';
  initialTemplate?: BotTemplateKey;
  initialPopover?: NewBotPopoverId | null;
  proposal?: NewBotOfferDraft | null;
  initialNameError?: string | null;
}) {
  const [shell] = useState(() => createDialogShell());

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
        <div className="min-h-[640px] w-full bg-background">
          <NewBotDialog
            openOverride={true}
            initialTemplate={initialTemplate}
            initialPopover={initialPopover}
            proposal={proposal}
            initialNameError={initialNameError}
          />
        </div>
      </TooltipProvider>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'Home/NewBotDialog',
  component: NewBotDialogStoryHarness,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof NewBotDialogStoryHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

export const DefaultBlankDark: Story = {
  args: { theme: 'dark', locale: 'zh-CN' },
};

export const DefaultBlankLight: Story = {
  args: { theme: 'light', locale: 'zh-CN' },
};

export const TemplatePrefilled: Story = {
  args: { theme: 'light', locale: 'zh-CN', initialTemplate: 'dev' },
};

export const ToolsAntigravityLock: Story = {
  args: {
    theme: 'dark',
    locale: 'zh-CN',
    initialTemplate: 'research',
    initialPopover: 'tools',
  },
};

export const EngineSegmentedPopover: Story = {
  args: {
    theme: 'dark',
    locale: 'zh-CN',
    initialTemplate: 'dev',
    initialPopover: 'engine',
  },
};

export const PrefilledFromOffer: Story = {
  args: {
    theme: 'dark',
    locale: 'zh-CN',
    proposal: SAMPLE_OFFER_DRAFT,
  },
};

export const NameValidationError: Story = {
  args: {
    theme: 'dark',
    locale: 'zh-CN',
    initialNameError: '这个名称已被使用',
  },
};

export const EnglishLocaleParity: Story = {
  args: {
    theme: 'light',
    locale: 'en',
    initialTemplate: 'dev',
  },
};
