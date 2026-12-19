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
});
