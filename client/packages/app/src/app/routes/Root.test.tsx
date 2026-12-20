import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import RootRoute from './Root';

import {
  acquirePtyEntry,
  destroyAllPtyEntries,
  hasPtyPoolEntry,
  usePtyStore,
} from '@/features/workspace-panel';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('RootRoute outer tab close semantics for attached Agent PTY', () => {
  beforeEach(() => {
    destroyAllPtyEntries();
    localStorage.clear();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setRightPanelOpen(false);
    resetWorkbenchState();
  });

  it('preserves backend Agent PTY (never calls DELETE /v1/terminals/:id) when closing attached terminal tab via outer SpaceTabBar ×', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const attachedTermId = 'term_agent_live_343';

    const wb = getWorkbenchActions();
    wb.openHomeTab(botId);
    const opened = wb.openToolTab(
      botId,
      {
        kind: 'terminal',
        title: 'Agent PTY',
        terminalId: attachedTermId,
      },
      'secondary',
    );
    wb.updateSpaceTab(botSpaceKey(botId), opened.id, {
      hasActiveProcess: true,
    });

    // Seed an active PTY pool entry bound to the attached backend terminal
    const poolKey = `${attachedTermId}:pane-1`;
    usePtyStore.getState().ensureSession(attachedTermId);
    acquirePtyEntry(poolKey, {
      cwd: '/workspace',
      branch: 'dev',
      wsUrl: null,
      connectPty: () =>
        Promise.resolve({
          wsUrl: 'ws://127.0.0.1:18421/ws/term',
          terminalId: attachedTermId,
        }),
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    await waitFor(() => {
      expect(hasPtyPoolEntry(poolKey)).toBe(true);
    });

    renderWithProviders(<RootRoute />, {
      route: `/b/${botId}`,
      shell: createTestShell(backend),
    });

    const closeBtn = await screen.findByTestId(`space-tab-close-${opened.id}`);
    await user.click(closeBtn);

    await waitFor(() => {
      const secondaryTabs =
        getWorkbenchState().spacesByKey[botSpaceKey(botId)]?.secondary?.tabs ??
        [];
      expect(secondaryTabs.some((t) => t.id === opened.id)).toBe(false);
    });

    // Must preserve backend Agent PTY without sending DELETE /v1/terminals/:id
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'DELETE' && r.path === `/v1/terminals/${attachedTermId}`,
      ),
    ).toBe(false);
  });
});
