import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { resetBootRestoreGuard } from '../model/boot-restore';

import { AddProjectDialog } from './AddProjectDialog';
import { CommandPaletteDialog } from './CommandPaletteDialog';
import { HomeView } from './HomeView';
import { MissionControlView } from './MissionControlView';
import { NewBotDialog } from './NewBotDialog';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('HomeView (C08) & MissionControl & Workbench Dialogs', () => {
  beforeEach(() => {
    resetBootRestoreGuard();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    getPrefsActions().setRightPanelOpen(false);
    getPrefsActions().setLastActiveRoute(null);
    getOverlaysActions().openDialog(null);
  });

  it('renders clean starting canvas without inbox waterfall, allows switching @Bot, and shows cold-start CTA when empty', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend({
      now: () => new Date('2026-11-23T10:00:00.000Z'),
    });
    renderWithProviders(<HomeView explicitNew />, {
      shell: createTestShell(backend),
    });

    const picker = await screen.findByTestId('home-bot-picker');
    expect(picker).toHaveTextContent('Dev Lead');
    // Zero inbox waterfall on HomeView
    expect(screen.queryByText('推送分支并创建 PR')).toBeNull();
    expect(screen.getByTestId('composer-editor')).toBeInTheDocument();

    await user.click(picker);
    const researcher = await screen.findByRole('menuitem', {
      name: /Researcher/,
    });
    await user.click(researcher);
    expect(screen.getByTestId('home-bot-picker')).toHaveTextContent(
      'Researcher',
    );
  });

  it('disables Composer and shows create-first-bot + add-repo strip on 0-bot / 0-project cold start', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(
      <HomeView explicitNew emptyBotsOverride emptyProjectsOverride />,
      { shell: createTestShell(backend) },
    );

    const createBotBtn = await screen.findByTestId('home-create-first-bot');
    expect(createBotBtn).toBeInTheDocument();
    expect(screen.getByTestId('composer-editor')).toHaveAttribute(
      'aria-disabled',
      'true',
    );
    expect(
      screen.getByTestId('composer-zero-projects-strip'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('composer-add-project'));
    expect(getOverlaysState().dialog).toBe('add-project');
  });

  it('resolves pending Needs you inbox items inside MissionControlView', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend({
      now: () => new Date('2026-11-23T10:00:00.000Z'),
    });
    renderWithProviders(<MissionControlView />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('推送分支并创建 PR')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '允许' }));
    await waitFor(() => {
      expect(screen.queryByText('推送分支并创建 PR')).toBeNull();
    });
    const cmdResolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && /^\/v1\/inbox\/[^/]+\/resolve$/.test(req.path),
    );
    expect(cmdResolveReq).toBeDefined();
    expect(cmdResolveReq?.body).toMatchObject({
      kind: 'cmd',
      decision: 'allow',
      decided_via: 'app',
      expected_args_hash: 'sha256:push-pr',
    });
    expect(
      cmdResolveReq?.headers?.['idempotency-key'] ??
        cmdResolveReq?.headers?.['Idempotency-Key'],
    ).toBeTruthy();
  });

  it('filters and executes keyboard navigation in CommandPaletteDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.addSession({ id: 's-wt5', title: 'wt-5-connectors' });
    getOverlaysActions().openDialog('palette');

    renderWithProviders(<CommandPaletteDialog />, {
      shell: createTestShell(backend),
    });

    const input = await screen.findByRole('combobox');
    await user.type(input, '切换到深色');
    expect(
      await screen.findByRole('option', { name: '切换到深色' }),
    ).toBeInTheDocument();

    await user.keyboard('{Enter}');
    expect(getPrefsState().theme).toBe('dark');
    expect(getOverlaysState().dialog).toBeNull();
  });

  it('validates and creates a new Bot from template in NewBotDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getOverlaysActions().openDialog('new-bot');

    renderWithProviders(<NewBotDialog />, {
      shell: createTestShell(backend),
    });

    const createBtn = await screen.findByRole('button', { name: /创建 Bot/ });
    await user.click(createBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent('请填写名称');

    const handleInput = screen.getByLabelText('名称');
    await user.type(handleInput, 'Dev Lead');
    await user.click(createBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '这个名称已被使用',
    );

    await user.click(screen.getByTestId('new-bot-template-trigger'));
    await user.click(await screen.findByRole('option', { name: '代码开发' }));
    expect(handleInput).toHaveValue('coder');
    await user.click(createBtn);

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'coder')).toBe(true);
    });
    expect(getOverlaysState().dialog).toBeNull();
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('info');
  });

  it('validates path and creates a project in AddProjectDialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    getOverlaysActions().openDialog('add-project');

    renderWithProviders(<AddProjectDialog />, {
      shell: createTestShell(backend),
    });

    const addBtn = await screen.findByRole('button', { name: '添加' });
    await user.click(addBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '请填写项目名称',
    );

    await user.type(screen.getByLabelText('项目名称'), 'ello-desktop');
    const pathInput = screen.getByLabelText('本地路径');
    await user.clear(pathInput);
    await user.type(pathInput, 'bad/relative');
    await user.click(addBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '路径需要以 ~/ 或 / 开头',
    );

    await user.clear(pathInput);
    await user.type(pathInput, '~/code/ello-desktop');
    await user.click(addBtn);

    await waitFor(() => {
      expect(backend.projects.some((p) => p.name === 'ello-desktop')).toBe(
        true,
      );
    });
    expect(getOverlaysState().dialog).toBeNull();
  });
});
