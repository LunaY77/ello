import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { BOT_TEMPLATES } from '../model/bot-templates';

import { NewBotDialog } from './NewBotDialog';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('NewBotDialog', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().closeOverlays();
    getOverlaysActions().openDialog('new-bot');
  });

  it('creates a blank bot cleanly without tool toggle controls', async () => {
    const blank = BOT_TEMPLATES.find((tpl) => tpl.key === 'blank');
    expect(blank?.engine).toBe('native');

    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).queryByTestId('new-bot-tools-trigger')).toBeNull();
    // Empty name disables primary submit button
    const submitBtn = within(dialog).getByTestId('new-bot-submit-btn');
    expect(submitBtn).toBeDisabled();
    expect(
      within(dialog).getByTestId('new-bot-perm-trigger'),
    ).toHaveTextContent('继承全局默认权限');

    await user.type(within(dialog).getByLabelText('名称'), 'blank-default-bot');
    expect(submitBtn).toBeEnabled();
    await user.click(submitBtn);

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'blank-default-bot')).toBe(
        true,
      );
    });
    const created = backend.bots.find((b) => b.name === 'blank-default-bot');
    expect(created?.default_harness_id).toBe('native');
    expect(created?.default_permission_mode).toBe('inherit');
  });

  it('supports folder selector and assigns folder_position as max(same folder) + 1', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.botFolders = [
      {
        id: 'fld_eng',
        name: '研发编队',
        position: 0,
        revision: 1,
        created_at: '2026-12-20T00:00:00.000Z',
        updated_at: '2026-12-20T00:00:00.000Z',
      },
    ];
    if (backend.bots[0]) {
      backend.bots[0].folder_id = 'fld_eng';
      backend.bots[0].folder_position = 3;
    }

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    const submitBtn = within(dialog).getByTestId('new-bot-submit-btn');
    expect(submitBtn).toBeDisabled();

    await user.type(within(dialog).getByLabelText('名称'), '   ');
    expect(submitBtn).toBeDisabled();

    await user.clear(within(dialog).getByLabelText('名称'));
    await user.type(within(dialog).getByLabelText('名称'), 'sec-reviewer');
    expect(submitBtn).toBeEnabled();

    await user.click(within(dialog).getByTestId('new-bot-folder-trigger'));
    const folderPop = await screen.findByTestId('new-bot-folder-popover');
    await user.click(
      within(folderPop).getByRole('option', { name: '研发编队' }),
    );
    expect(
      within(dialog).getByTestId('new-bot-folder-trigger'),
    ).toHaveTextContent('研发编队');

    await user.click(submitBtn);

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'sec-reviewer')).toBe(true);
    });
    const created = backend.bots.find((b) => b.name === 'sec-reviewer');
    expect(created?.folder_id).toBe('fld_eng');
    expect(created?.folder_position).toBe(4);
    expect(created?.default_permission_mode).toBe('inherit');
  });

  it('switches engines and applies the Antigravity research template', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByTestId('new-bot-model-trigger'));
    const enginePop = await screen.findByTestId('new-bot-engine-popover');
    await user.click(within(enginePop).getByRole('tab', { name: 'AGY' }));
    const firstAgyModel = within(enginePop).getAllByRole('option')[0];
    if (!firstAgyModel) throw new Error('expected at least one AGY model');
    await user.click(firstAgyModel);

    // Switch to the AGY template (深度调研)
    await user.click(within(dialog).getByTestId('new-bot-template-trigger'));
    const tplPop = await screen.findByTestId('new-bot-template-popover');
    await user.click(within(tplPop).getByRole('option', { name: '深度调研' }));

    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'deep-dive')).toBe(true);
    });
    const created = backend.bots.find((b) => b.name === 'deep-dive');
    expect(created?.default_harness_id).toBe('agy');
    expect(created?.default_permission_mode).toBe('ask');
  });

  it('supports 1-click segmented effort control and prefilled offer submission', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({ id: 'sess-offer-1', title: 'lead' });
    const onAccepted = vi.fn();

    getOverlaysActions().openNewBotDialogFromOffer({
      sessionId: session.id,
      offerId: 'offer_rel_01',
      proposerBotId: 'bot_lead',
      proposerBotName: 'lead',
      proposal: {
        name: '发布守门员',
        role: '发版前核验构建与依赖',
        avatar_ref: 'preset:shiba',
        initial_soul: '核验 CI、依赖与变更日志。',
        default_harness_id: 'claude',
        default_effort: 'high',
        default_permission_mode: 'accept_edits',
      },
    });

    renderWithProviders(<NewBotDialog onAcceptedOffer={onAccepted} />, {
      shell: createTestShell(backend),
    });

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText('名称')).toHaveValue('发布守门员');
    expect(dialog).toHaveTextContent('来自 lead 的创建提议');

    // Change effort via 1-click segmented control
    const seg = within(dialog).getByTestId('new-bot-effort-segmented');
    await user.click(within(seg).getByRole('radio', { name: '极高' }));
    expect(within(seg).getByRole('radio', { name: '极高' })).toHaveAttribute(
      'aria-checked',
      'true',
    );

    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === '发布守门员')).toBe(true);
    });
    // Offer submission MUST route through atomic resolveBotOffer with override_proposal and NEVER call POST /v1/bots directly.
    expect(
      backend.requests.some(
        (r) => r.method === 'POST' && r.path === '/v1/bots',
      ),
    ).toBe(false);
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path === `/v1/sessions/${session.id}/bot-offers/offer_rel_01`,
      ),
    ).toBe(true);
    expect(onAccepted).toHaveBeenCalledTimes(1);
    const created = backend.bots.find((b) => b.name === '发布守门员');
    expect(created?.default_effort).toBe('max');
    expect(getOverlaysState().dialog).toBeNull();
    expect(getOverlaysState().newBotOfferDraft).toBeNull();
  });

  it('rejects cancelled offer submission via atomic resolveBotOffer 409 without creating a Bot', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-cancelled',
      title: 'lead',
    });
    backend.inbox.push({
      id: 'offer_cancelled_dialog',
      kind: 'bot_offer',
      state: 'cancelled',
      outcome: 'dismissed',
      bot_id: 'bot_lead',
      session_id: session.id,
      run_id: null,
      title: 'Create Bot',
      summary: 'Cancelled offer',
      payload: {},
      resolution: { status: 'cancelled' },
      created_at: backend.stamp(),
      resolved_at: backend.stamp(),
      expires_at: null,
      revision: 2,
    });

    getOverlaysActions().openNewBotDialogFromOffer({
      sessionId: session.id,
      offerId: 'offer_cancelled_dialog',
      expectedRevision: 1,
      proposerBotId: 'bot_lead',
      proposerBotName: 'lead',
      proposal: {
        name: '被取消的机器人',
        role: '不应被创建',
        avatar_ref: 'preset:shiba',
        initial_soul: '不应落盘。',
        default_harness_id: 'claude',
      },
    });

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    const botsBefore = backend.bots.length;
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) =>
            r.method === 'POST' &&
            r.path ===
              `/v1/sessions/${session.id}/bot-offers/offer_cancelled_dialog`,
        ),
      ).toBe(true);
    });
    expect(
      backend.requests.some(
        (r) => r.method === 'POST' && r.path === '/v1/bots',
      ),
    ).toBe(false);
    expect(backend.bots).toHaveLength(botsBefore);
  });

  it('validates duplicate names against paused bots and avoids duplicate H1 heading in SOUL.md', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    // QA Watch is seeded with paused: true in FakeBackend
    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    const nameInput = within(dialog).getByLabelText('名称');
    await user.type(nameInput, 'QA Watch');
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    // Rejected before submission because paused bots are included in name check
    expect(backend.bots.filter((b) => b.name === 'QA Watch')).toHaveLength(1);

    await user.clear(nameInput);
    await user.type(nameInput, 'custom-heading-bot');
    const soulInput = within(dialog).getByLabelText('人设与指令');
    await user.type(soulInput, '# Custom Heading\n\nFollow strict gates.');
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'custom-heading-bot')).toBe(
        true,
      );
    });
    const created = backend.bots.find((b) => b.name === 'custom-heading-bot');
    expect(created).toBeDefined();
    if (!created) return;
    expect(backend.souls[created.id]).toBe(
      '# Custom Heading\n\nFollow strict gates.\n',
    );
  });

  it('locks preset avatar when editing an offer name (reviewer -> reviewer123) without mutating avatar_ref', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-lock',
      title: 'lead',
    });

    getOverlaysActions().openNewBotDialogFromOffer({
      sessionId: session.id,
      offerId: 'offer_lock_01',
      proposerBotId: 'bot_lead',
      proposerBotName: 'lead',
      proposal: {
        name: 'reviewer',
        role: 'PR Reviewer',
        avatar_ref: null,
        initial_soul: 'Review carefully.',
        default_harness_id: 'claude',
      },
      focusNameOnConflict: true,
    });

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    const avatarImg = dialog.querySelector('img');
    const initialSrc = avatarImg?.getAttribute('src');
    expect(initialSrc).toBeTruthy();

    const nameInput = within(dialog).getByLabelText<HTMLInputElement>('名称');
    await waitFor(() => {
      expect(nameInput).toHaveFocus();
      expect(nameInput.selectionStart).toBe(0);
      expect(nameInput.selectionEnd).toBe('reviewer'.length);
    });
    await user.type(nameInput, '{ArrowRight}123');
    expect(nameInput).toHaveValue('reviewer123');
    expect(dialog.querySelector('img')?.getAttribute('src')).toBe(initialSrc);

    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));
    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'reviewer123')).toBe(true);
    });
    const created = backend.bots.find((b) => b.name === 'reviewer123');
    expect(created?.avatar_ref).toMatch(/^preset:/);
  });
});
