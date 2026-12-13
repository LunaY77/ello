import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { ConnectorsView } from './ConnectorsView';

import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('ConnectorsView', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders QQ and Feishu cards, expands QQ config, updates mode and endpoint', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    const qqCard = await screen.findByRole('article', { name: 'QQ' });
    const feishuCard = screen.getByRole('article', { name: '飞书' });
    expect(qqCard).toHaveTextContent('OneBot v11');
    expect(feishuCard).toHaveTextContent('长连接');
    expect(
      screen.getByText(/引用某条消息或 @Bot 时会自动交给对应 Bot/),
    ).toBeInTheDocument();

    // Expand QQ connection config
    await user.click(within(qqCard).getByRole('button', { name: '连接配置' }));
    expect(within(qqCard).getByText('2 人')).toBeInTheDocument();

    // Switch to Reverse WS
    const revBtn = within(qqCard).getByRole('button', { name: '反向 WS' });
    await user.click(revBtn);
    await waitFor(() => {
      expect(revBtn).toHaveAttribute('aria-pressed', 'true');
    });
    expect(backend.connectors[0]?.transport_mode).toBe('reverse');

    // Edit endpoint and blur
    const epInput = within(qqCard).getByLabelText('地址');
    await user.clear(epInput);
    await user.type(epInput, 'ws://127.0.0.1:4002');
    await user.tab();

    await waitFor(() => {
      expect(backend.connectors[0]?.endpoint).toBe('ws://127.0.0.1:4002');
    });
  });

  it('toggles allowed bot chips, changes default reply bot, and adds a connector', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    const qqCard = await screen.findByRole('article', { name: 'QQ' });

    // Toggle QA Watch chip on QQ
    const qaChip = within(qqCard).getByRole('button', { name: 'QA Watch' });
    expect(qaChip).toHaveAttribute('aria-pressed', 'false');
    await user.click(qaChip);
    await waitFor(() => {
      expect(qaChip).toHaveAttribute('aria-pressed', 'true');
    });

    // Change default reply bot via dropdown
    await user.click(
      within(qqCard).getByRole('button', { name: /QQ 默认回复的 Bot/ }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: 'Researcher' }),
    );
    await waitFor(() => {
      expect(backend.connectors[0]?.default_bot_id).toBe(
        backend.botIdByHandle('Researcher'),
      );
    });

    // Add a new connector from dropdown
    await user.click(screen.getByRole('button', { name: '添加连接器' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Slack' }));
    expect(
      await screen.findByRole('article', { name: 'Slack' }),
    ).toBeInTheDocument();
  });

  it('supports Feishu App ID editing, always-visible Probe button, and delete confirmation', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    const feishuCard = await screen.findByRole('article', { name: '飞书' });

    // Probe button is permanently visible in header (even without last_error)
    await user.click(
      within(feishuCard).getByRole('button', { name: '测试连接' }),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            /^\/v1\/connectors\/[^/]+\/probe$/.test(req.path),
        ),
      ).toBe(true);
    });

    // Expand config -> Feishu exposes editable App ID input
    await user.click(
      within(feishuCard).getByRole('button', { name: '连接配置' }),
    );
    const appIdInput = within(feishuCard).getByLabelText('App ID');
    await user.clear(appIdInput);
    await user.type(appIdInput, 'cli_updated_app_id');
    await user.tab();
    await waitFor(() => {
      expect(backend.connectors.find((c) => c.kind === 'feishu')?.app_id).toBe(
        'cli_updated_app_id',
      );
    });

    // Delete connector via confirmation modal
    await user.click(
      within(feishuCard).getByRole('button', { name: '删除连接器 飞书' }),
    );
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '确认删除' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'DELETE' &&
            /^\/v1\/connectors\/[^/]+$/.test(req.path),
        ),
      ).toBe(true);
    });
  });

  it('adds GitHub connector with zero-config auto-connect and renders scopes, quota, and SSH repo mapping', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    await screen.findByRole('article', { name: 'QQ' });
    await user.click(screen.getByRole('button', { name: '添加连接器' }));
    await user.click(await screen.findByRole('menuitem', { name: 'GitHub' }));

    const ghCard = await screen.findByRole('article', { name: 'GitHub' });
    expect(ghCard).toHaveTextContent('已连接');
    await waitFor(() => {
      expect(within(ghCard).getByText(/gh CLI · @LunaY77/)).toBeInTheDocument();
    });
    expect(within(ghCard).getByText('repo')).toBeInTheDocument();
    expect(within(ghCard).getByText('read:org')).toBeInTheDocument();
    expect(within(ghCard).getByText('4,982 / 5,000')).toBeInTheDocument();
    expect(within(ghCard).getByText('LunaY77/ello')).toBeInTheDocument();
    expect(
      within(ghCard).getByText('(github-work→github.com)'),
    ).toBeInTheDocument();

    // Expand config -> GitHub uses gh_uid placeholder instead of QQ/open_id
    await user.click(within(ghCard).getByRole('button', { name: '连接配置' }));
    expect(
      within(ghCard).getByPlaceholderText('gh_uid:<数字 ID>'),
    ).toBeInTheDocument();
  });

  it('exposes dedicated Webhook Secret (encrypt_key) input for GitHub PAT mode', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const coderId = backend.botIdByHandle('Coder') ?? 'bot_coder';
    backend.connectors.push({
      id: 'conn_gh_pat',
      kind: 'github',
      name: 'GitHub PAT',
      mark: 'GH',
      enabled: true,
      transport_mode: 'reverse',
      endpoint: null,
      app_id: null,
      has_secret: true,
      secret_source: 'keyring',
      has_encrypt_key: false,
      encrypt_key_source: 'none',
      config: { auth_mode: 'pat', host: 'github.com' },
      default_bot_id: coderId,
      connection_state: 'connected',
      last_error: null,
      last_connected_at: '2026-12-13T08:00:00Z',
      whitelist_count: 0,
      allowed_bot_ids: [coderId],
      revision: 1,
      created_at: '2026-12-13T08:00:00Z',
      updated_at: '2026-12-13T08:00:00Z',
    });

    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    const ghPatCard = await screen.findByRole('article', {
      name: 'GitHub PAT',
    });
    await user.click(
      within(ghPatCard).getByRole('button', { name: '连接配置' }),
    );
    const whInput = within(ghPatCard).getByLabelText('Webhook Secret');
    await user.type(whInput, 'whsec_new_secret_123');
    await user.click(
      within(ghPatCard).getByRole('button', { name: '保存密钥' }),
    );
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'PATCH' && req.path === '/v1/connectors/conn_gh_pat',
        ),
      ).toBe(true);
    });
  });
});
