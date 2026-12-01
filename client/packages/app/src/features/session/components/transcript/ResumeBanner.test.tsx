import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { describe, expect, it, vi } from 'vitest';

import { HandoffDialog } from './HandoffDialog';
import { ResumeBanner } from './ResumeBanner';

import type { WorkbenchBot } from '@/lib/api';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const SAMPLE_BOTS: WorkbenchBot[] = [
  {
    id: 'dev-lead',
    icon: 'code',
    color: 'indigo',
    role: { zh: '开发负责人', en: 'Dev lead' },
    status: 'idle',
    enabled: true,
    engine: 'claude',
    model: 'Claude Opus 5.5',
    effort: 'medium',
    fast: false,
    perm: 'default',
    computer: 'local',
    projects: ['ello'],
    skills: [],
    tools: { web: true, browser: true, term: true },
    patrol: { on: false, every: '4h' },
    memTidy: { on: true },
    mute: false,
    notify: { ask: true, done: true, fail: true },
    soul: '',
    memory: [],
  },
  {
    id: 'researcher',
    icon: 'telescope',
    color: 'jade',
    role: { zh: '技术调研', en: 'Researcher' },
    status: 'idle',
    enabled: true,
    engine: 'agy',
    model: 'Gemini 4 Hydrogen',
    effort: 'high',
    fast: false,
    perm: 'ask',
    computer: 'local',
    projects: ['ello'],
    skills: [],
    tools: { web: true, browser: false, term: false },
    patrol: { on: false, every: '4h' },
    memTidy: { on: true },
    mute: false,
    notify: { ask: true, done: true, fail: true },
    soul: '',
    memory: [],
  },
];

describe('ResumeBanner & HandoffDialog (FE-P1-6 / D3 / D12)', () => {
  it('renders interrupted banner with one-click Resume CTA', async () => {
    const onResume = vi.fn();
    const user = userEvent.setup();
    const { container } = renderWithProviders(
      <ResumeBanner kind="interrupted" onResume={onResume} />,
    );

    const banner = screen.getByTestId('resume-banner');
    expect(banner).toHaveTextContent('上次运行已中断');
    await user.click(within(banner).getByRole('button', { name: '继续运行' }));
    expect(onResume).toHaveBeenCalledWith(undefined);

    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations).toEqual([]);
  });

  it('renders MODEL_UNAVAILABLE banner with fallback model switcher and cross-harness handoff notice', async () => {
    const onResume = vi.fn();
    const user = userEvent.setup();
    renderWithProviders(
      <ResumeBanner
        kind="model_unavailable"
        unavailableModel="Gemini 4 Hydrogen"
        currentHarness="Antigravity"
        fallbackModels={[
          { model: 'Gemini 4 Flash', harness: 'Antigravity' },
          { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
        ]}
        onResume={onResume}
      />,
    );

    const select = screen.getByLabelText('备选模型');
    expect(screen.queryByText(/跨引擎交接待生效/)).toBeNull();

    await user.selectOptions(select, 'Claude Sonnet 5.5');
    expect(
      screen.getByText(/跨引擎交接待生效：Antigravity → Claude Code/),
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole('button', { name: '使用 Claude Sonnet 5.5 继续' }),
    );
    expect(onResume).toHaveBeenCalledWith({
      model: 'Claude Sonnet 5.5',
      harness: 'Claude Code',
    });
  });

  it('submits HandoffDialog with target bot, chosen strategy (3 options), and optional note', async () => {
    const onConfirm = vi.fn();
    const user = userEvent.setup();
    renderWithProviders(
      <HandoffDialog
        open
        onOpenChange={vi.fn()}
        sourceLabel="@dev-lead · Claude Code"
        currentBotId="dev-lead"
        bots={SAMPLE_BOTS}
        onConfirm={onConfirm}
      />,
    );

    const dialog = await screen.findByRole('dialog');
    expect(
      within(dialog).getByText(/原会话保持原样不修改/),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText('最新状态摘要（推荐）'),
    ).toBeInTheDocument();
    expect(within(dialog).getByText('摘要 + 最近轮次原文')).toBeInTheDocument();
    expect(within(dialog).getByText('完整对话投影')).toBeInTheDocument();

    await user.click(within(dialog).getByText('摘要 + 最近轮次原文'));
    await user.type(
      within(dialog).getByLabelText('交接说明（可选）'),
      '请继续排查 SQLite 事务边界',
    );
    await user.click(
      within(dialog).getByRole('button', { name: '开启关联会话' }),
    );

    expect(onConfirm).toHaveBeenCalledWith({
      targetBotId: 'researcher',
      strategy: 'recent_turns',
      note: '请继续排查 SQLite 事务边界',
    });
  });
});
