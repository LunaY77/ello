import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { BotSettingsView } from './BotSettingsView';

import type { Bot, UpdateBotInput } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeAgyBot(backend: FakeBackend, web: boolean): Bot {
  const base = backend.bots[0];
  if (!base) throw new Error('expected seeded bot in FakeBackend');
  return {
    ...base,
    id: 'bot-agy-1',
    name: 'research-agy',
    default_harness_id: 'agy',
    tools_config: {
      web,
      browser: true,
      terminal: true,
      computer_use: false,
    },
  };
}

describe('BotSettingsView & BotInfoDrills AGY tools_config.web', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('reflects real tools_config.web=false in the Tools count for AGY bots', async () => {
    const backend = new FakeBackend();
    const bot = makeAgyBot(backend, false);
    const noop = vi.fn(() => Promise.resolve());

    renderWithProviders(
      <BotSettingsView
        bot={bot}
        allBots={[bot]}
        projects={[]}
        connectors={[]}
        memoryTopicCount={0}
        botDrill={null}
        onSetBotDrill={vi.fn()}
        onBackToHome={vi.fn()}
        onPopoutSoul={vi.fn()}
        onUpdateBot={noop}
        onBindProject={noop}
        onToggleProject={noop}
        onToggleConnector={noop}
        onDeleteMemoryTopic={noop}
        onRequestDelete={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );

    const toolsRow = await screen.findByRole('button', { name: /工具/ });
    expect(toolsRow).toHaveTextContent('2');
    expect(toolsRow).not.toHaveTextContent('3');
  });

  it('allows toggling web search on and off in Tools drill-in for AGY bots and updates Tools count', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const patches: Omit<UpdateBotInput, 'expected_revision'>[] = [];
    const noop = vi.fn(() => Promise.resolve());

    function Harness() {
      const [bot, setBot] = useState(() => makeAgyBot(backend, false));
      const [drill, setDrill] = useState<'tools' | null>('tools');
      return (
        <BotSettingsView
          bot={bot}
          allBots={[bot]}
          projects={[]}
          connectors={[]}
          memoryTopicCount={0}
          botDrill={drill}
          onSetBotDrill={(next) => {
            setDrill(next === 'tools' ? 'tools' : null);
          }}
          onBackToHome={vi.fn()}
          onPopoutSoul={vi.fn()}
          onUpdateBot={(patch) => {
            patches.push(patch);
            if (patch.tools_config) {
              const nextTools = patch.tools_config;
              setBot((prev) => ({ ...prev, tools_config: nextTools }));
            }
            return Promise.resolve();
          }}
          onBindProject={noop}
          onToggleProject={noop}
          onToggleConnector={noop}
          onDeleteMemoryTopic={noop}
          onRequestDelete={vi.fn()}
        />
      );
    }

    renderWithProviders(<Harness />, { shell: createTestShell(backend) });

    expect(screen.queryByTestId('bot-tool-web-agy-locked')).toBeNull();
    const webSwitch = await screen.findByRole('switch', { name: '联网搜索' });
    expect(webSwitch).not.toBeDisabled();
    expect(webSwitch).toHaveAttribute('aria-checked', 'false');

    // Enable web search -> persists web: true
    await user.click(webSwitch);
    expect(webSwitch).toHaveAttribute('aria-checked', 'true');
    expect(patches[0]).toEqual({
      tools_config: {
        web: true,
        browser: true,
        terminal: true,
        computer_use: false,
      },
    });

    // Disable web search -> persists web: false
    await user.click(webSwitch);
    expect(webSwitch).toHaveAttribute('aria-checked', 'false');
    expect(patches[1]).toEqual({
      tools_config: {
        web: false,
        browser: true,
        terminal: true,
        computer_use: false,
      },
    });

    // Navigate back to settings overview -> Tools row shows count 2
    await user.click(screen.getByRole('button', { name: '返回' }));
    const toolsRow = await screen.findByRole('button', { name: /工具/ });
    expect(toolsRow).toHaveTextContent('2');
  });

  it('unifies Pause bot switch, hides unimplemented fake schedule/skills rows, excludes computer_use from toolCount, and drills into multi-project selection', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const base = makeAgyBot(backend, true);
    const multiProjBot: Bot = {
      ...base,
      paused: true,
      project_ids: ['proj-1', 'proj-2'],
      tools_config: {
        web: true,
        browser: false,
        terminal: true,
        computer_use: true,
      },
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

    // Hidden fake settings must not render
    expect(screen.queryByRole('switch', { name: '记忆整理' })).toBeNull();
    expect(screen.queryByRole('switch', { name: '定时巡检' })).toBeNull();
    expect(screen.queryByRole('button', { name: /^技能/ })).toBeNull();

    // Tools count counts only [web, browser, terminal] (2), ignoring computer_use=true
    const toolsRow = screen.getByRole('button', { name: /工具/ });
    expect(toolsRow).toHaveTextContent('2');

    // Multi-project drill-in displays "ello-core +1" and opens 'projects' drill
    const projectsRow = screen.getByRole('button', { name: /关联项目/ });
    expect(projectsRow).toHaveTextContent('ello-core +1');
    await user.click(projectsRow);
    expect(onSetBotDrill).toHaveBeenCalledWith('projects');
  });
});
