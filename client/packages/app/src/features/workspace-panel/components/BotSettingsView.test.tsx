import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { BotSettingsView } from './BotSettingsView';

import type { Bot } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeAgyBot(backend: FakeBackend): Bot {
  const base = backend.bots[0];
  if (!base) throw new Error('expected seeded bot in FakeBackend');
  return {
    ...base,
    id: 'bot-agy-1',
    name: 'research-agy',
    default_harness_id: 'agy',
  };
}

describe('BotSettingsView & BotInfoDrills', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('unifies Pause bot switch, omits tool toggles and fake schedule/skills rows, and drills into multi-project selection', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const base = makeAgyBot(backend);
    const multiProjBot: Bot = {
      ...base,
      paused: true,
      project_ids: ['proj-1', 'proj-2'],
    };
    const onSetBotDrill = vi.fn();
    const onTogglePause = vi.fn(() => Promise.resolve());
    const noop = vi.fn(() => Promise.resolve());

    const seedProj = backend.projects[0];
    if (!seedProj) throw new Error('expected seeded project in FakeBackend');

    renderWithProviders(
      <BotSettingsView
        bot={multiProjBot}
        allBots={[multiProjBot]}
        projects={[
          {
            ...seedProj,
            id: 'proj-1',
            name: 'ello-core',
            root_path: '/code/ello-core',
          },
          {
            ...seedProj,
            id: 'proj-2',
            name: 'ello-desktop',
            root_path: '/code/ello-desktop',
          },
        ]}
        connectors={[]}
        memoryTopicCount={3}
        botDrill={null}
        onSetBotDrill={onSetBotDrill}
        onBackToHome={vi.fn()}
        onPopoutSoul={vi.fn()}
        onUpdateBot={noop}
        onTogglePause={onTogglePause}
        onToggleProject={noop}
        onToggleConnector={noop}
        onDeleteMemoryTopic={noop}
        onRequestDelete={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    // Unified Pause bot switch reflects paused=true
    const pauseSwitch = await screen.findByRole('switch', { name: '暂停 Bot' });
    expect(pauseSwitch).toHaveAttribute('aria-checked', 'true');
    await user.click(pauseSwitch);
    expect(onTogglePause).toHaveBeenCalledTimes(1);

    // Removed tool toggle row and hidden fake settings must not render
    expect(screen.queryByRole('button', { name: /^工具/ })).toBeNull();
    expect(screen.queryByRole('switch', { name: '记忆整理' })).toBeNull();
    expect(screen.queryByRole('switch', { name: '定时巡检' })).toBeNull();
    expect(screen.queryByRole('button', { name: /^技能/ })).toBeNull();

    // Multi-project drill-in displays "ello-core +1" and opens 'projects' drill
    const projectsRow = screen.getByRole('button', { name: /关联项目/ });
    expect(projectsRow).toHaveTextContent('ello-core +1');
    await user.click(projectsRow);
    expect(onSetBotDrill).toHaveBeenCalledWith('projects');
  });
});
