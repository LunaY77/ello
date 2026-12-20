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

describe('NewBotDialog v2.1', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().openDialog('new-bot');
  });

  it('defaults blank template tools to web/browser/terminal all enabled and submits them as true', async () => {
    const blank = BOT_TEMPLATES.find((tpl) => tpl.key === 'blank');
    expect(blank?.tools).toEqual({ web: true, browser: true, terminal: true });

    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    // Row 3 tools pill displays 3/3 by default
    const toolsTrigger = within(dialog).getByTestId('new-bot-tools-trigger');
    expect(toolsTrigger).toHaveTextContent('3/3');

    await user.click(toolsTrigger);
    const toolsPopover = await screen.findByTestId('new-bot-tools-popover');
    expect(
      within(toolsPopover).getByRole('switch', { name: '联网搜索' }),
    ).toHaveAttribute('aria-checked', 'true');
    expect(
      within(toolsPopover).getByRole('switch', { name: '内嵌浏览器' }),
    ).toHaveAttribute('aria-checked', 'true');
    expect(
      within(toolsPopover).getByRole('switch', { name: '终端命令' }),
    ).toHaveAttribute('aria-checked', 'true');

    await user.click(toolsTrigger);
    await user.type(within(dialog).getByLabelText('名称'), 'blank-default-bot');
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'blank-default-bot')).toBe(
        true,
      );
    });
    const created = backend.bots.find((b) => b.name === 'blank-default-bot');
    expect(created?.tools_config).toEqual({
      web: true,
      browser: true,
      terminal: true,
      computer_use: false,
    });
  });

  it('allows toggling web search off for Antigravity and submits tools_config.web=false', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<NewBotDialog />, { shell: createTestShell(backend) });

    const dialog = await screen.findByRole('dialog');
    // Turn off web search while on default native engine first, then switch engine to Antigravity
    await user.click(within(dialog).getByTestId('new-bot-tools-trigger'));
    const toolsPop1 = await screen.findByTestId('new-bot-tools-popover');
    const initialWebSwitch = within(toolsPop1).getByRole('switch', {
      name: '联网搜索',
    });
    await user.click(initialWebSwitch);
    expect(initialWebSwitch).toHaveAttribute('aria-checked', 'false');

    await user.click(within(dialog).getByTestId('new-bot-model-trigger'));
    const enginePop = await screen.findByTestId('new-bot-engine-popover');
    await user.click(within(enginePop).getByRole('tab', { name: 'AGY' }));
    const firstAgyModel = within(enginePop).getAllByRole('option')[0];
    if (!firstAgyModel) throw new Error('expected at least one AGY model');
    await user.click(firstAgyModel);

    // Switching engine to AGY preserves web=false instead of forcing it back to true
    expect(
      within(dialog).getByTestId('new-bot-tools-trigger'),
    ).toHaveTextContent('2/3');

    // Switch to the AGY template (深度调研: default web=true, browser=true, terminal=false)
    await user.click(within(dialog).getByTestId('new-bot-template-trigger'));
    const tplPop = await screen.findByTestId('new-bot-template-popover');
    await user.click(within(tplPop).getByRole('option', { name: '深度调研' }));

    // Re-open tools popover: AGY web switch defaults to true, is NOT locked, and can be toggled off
    await user.click(within(dialog).getByTestId('new-bot-tools-trigger'));
    const toolsPop2 = await screen.findByTestId('new-bot-tools-popover');
    expect(
      within(toolsPop2).queryByTestId('new-bot-tool-web-agy-locked'),
    ).toBeNull();
    const agyWebSwitch = within(toolsPop2).getByRole('switch', {
      name: '联网搜索',
    });
    expect(agyWebSwitch).not.toBeDisabled();
    expect(agyWebSwitch).toHaveAttribute('aria-checked', 'true');

    await user.click(agyWebSwitch);
    expect(agyWebSwitch).toHaveAttribute('aria-checked', 'false');

    // Close popover and submit, verifying tools_config.web is persisted as false
    await user.click(within(dialog).getByTestId('new-bot-tools-trigger'));
    expect(
      within(dialog).getByTestId('new-bot-tools-trigger'),
    ).toHaveTextContent('1/3');
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'deep-dive')).toBe(true);
    });
    const created = backend.bots.find((b) => b.name === 'deep-dive');
    expect(created?.default_harness_id).toBe('agy');
    expect(created?.tools_config).toEqual({
      web: false,
      browser: true,
      terminal: false,
      computer_use: false,
    });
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
        tools_config: { web: true, browser: false, terminal: true },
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
    expect(onAccepted).toHaveBeenCalledTimes(1);
    const created = backend.bots.find((b) => b.name === '发布守门员');
    expect(created?.default_effort).toBe('max');
    expect(getOverlaysState().dialog).toBeNull();
    expect(getOverlaysState().newBotOfferDraft).toBeNull();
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

    const nameInput = within(dialog).getByLabelText('名称');
    await user.type(nameInput, '123');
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
