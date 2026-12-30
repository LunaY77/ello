import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createMemoryRouter, RouterProvider } from 'react-router';
import { beforeEach, describe, expect, it } from 'vitest';

import BotRoute from './Bot';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

describe('BotRoute (/b/:botId single-layer Bot profile)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
  });

  it('removes /b/:botId?tab=chats lobby and renders single-layer 3-tab Bot profile with clean URL sync', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const botId = SEED_BOT_IDS.devLead;

    const router = createMemoryRouter(
      [
        { path: '/', element: <div data-testid="home-route">Home</div> },
        { path: '/b/:botId', element: <BotRoute /> },
      ],
      { initialEntries: [`/b/${botId}?tab=chats`] },
    );

    renderRouter(router, shell);

    // Renders single-layer Bot profile immediately (zero chats lobby, zero second-level anchor bar)
    const tablist = await screen.findByTestId('bot-profile-tablist');
    expect(within(tablist).getAllByRole('tab')).toHaveLength(3);
    expect(screen.getByTestId('bot-header-tab-overview')).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.queryByTestId('bot-config-anchors')).toBeNull();
    expect(screen.queryByTestId('bot-overview-tab-chats')).toBeNull();

    // Obsolete ?tab=chats query param is stripped automatically
    await waitFor(() => {
      expect(router.state.location.search).toBe('');
    });

    // Switch to Memory & Skills tab -> URL syncs ?tab=memory
    await user.click(screen.getByTestId('bot-header-tab-memory'));
    expect(screen.getByTestId('bot-skills-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-config-section-memory')).toBeInTheDocument();
    expect(router.state.location.search).toBe('?tab=memory');

    // Switch to Permissions & Bindings tab -> URL syncs ?tab=permissions
    await user.click(screen.getByTestId('bot-header-tab-permissions'));
    expect(
      screen.getByTestId('bot-config-section-permissions'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('bot-config-section-connectors'),
    ).toBeInTheDocument();
    expect(router.state.location.search).toBe('?tab=permissions');
  });
});

function renderRouter(
  router: ReturnType<typeof createMemoryRouter>,
  shell: ReturnType<typeof createTestShell>,
) {
  return render(
    <TooltipProvider>
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <RouterProvider router={router} />
      </ConnectionProvider>
    </TooltipProvider>,
  );
}
