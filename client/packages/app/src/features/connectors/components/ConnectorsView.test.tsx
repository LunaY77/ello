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

  it('removes ghost QQ/Slack/Webhook presets and cards, exposing only registered GitHub and Feishu adapters', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    const feishuCard = await screen.findByRole('article', { name: '飞书' });
    expect(feishuCard).toHaveTextContent('长连接');
    // Legacy/ghost QQ card must never be rendered
    expect(screen.queryByRole('article', { name: 'QQ' })).toBeNull();
    expect(
      screen.getByText(/引用某条消息或 @Bot 时会自动交给对应 Bot/),
    ).toBeInTheDocument();

    // Add Connector menu offers ONLY GitHub and Feishu
    await user.click(screen.getByRole('button', { name: '添加连接器' }));
    expect(
      await screen.findByRole('menuitem', { name: 'GitHub' }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('menuitem', { name: 'Feishu' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: 'QQ' })).toBeNull();
    expect(screen.queryByRole('menuitem', { name: 'Slack' })).toBeNull();
    expect(screen.queryByRole('menuitem', { name: 'Webhook' })).toBeNull();
  });

  it('supports DM and Group whitelist entries, toggles allowed bot chips, and updates default reply bot on Feishu', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    const feishuCard = await screen.findByRole('article', { name: '飞书' });

    // Toggle QA Watch chip on Feishu
    const qaChip = within(feishuCard).getByRole('button', { name: 'QA Watch' });
    const wasPressed = qaChip.getAttribute('aria-pressed') === 'true';
    await user.click(qaChip);
    await waitFor(() => {
      expect(qaChip).toHaveAttribute('aria-pressed', String(!wasPressed));
    });

    // Change default reply bot via dropdown
    await user.click(
      within(feishuCard).getByRole('button', { name: /飞书 默认回复的 Bot/ }),
    );
    await user.click(
      await screen.findByRole('menuitem', { name: 'Researcher' }),
    );
    await waitFor(() => {
      expect(
        backend.connectors.find((c) => c.kind === 'feishu')?.default_bot_id,
      ).toBe(backend.botIdByHandle('Researcher'));
    });

    // Expand config and add a Group whitelist entry (peer_kind: 'group')
    await user.click(
      within(feishuCard).getByRole('button', { name: '连接配置' }),
    );
    const kindGroup = within(feishuCard).getByRole('group', {
      name: '白名单会话类型',
    });
    await user.click(within(kindGroup).getByRole('button', { name: '群聊' }));
    await user.type(
      within(feishuCard).getByLabelText('白名单联系人 ID'),
      'oc_feishu_group_329',
    );
    await user.type(
      within(feishuCard).getByLabelText('白名单备注名'),
      '研发协同群',
    );
    await user.click(
      within(feishuCard).getByRole('button', { name: '加入白名单' }),
    );

    await waitFor(() => {
      const wlReq = backend.requests.find(
        (req) => req.method === 'POST' && /\/whitelist$/.test(req.path),
      );
      expect(wlReq?.body).toMatchObject({
        peer_id: 'oc_feishu_group_329',
        display_name: '研发协同群',
        peer_kind: 'group',
      });
    });
    expect(
      await within(feishuCard).findByText('研发协同群'),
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

    await screen.findByRole('article', { name: '飞书' });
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

    // Expand config -> GitHub uses gh_uid placeholder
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

  it('manages GitHub per-Bot ACL policy (All vs Selected bots) and filters audit logs cleanly', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    await screen.findByRole('article', { name: '飞书' });
    await user.click(screen.getByRole('button', { name: '添加连接器' }));
    await user.click(await screen.findByRole('menuitem', { name: 'GitHub' }));

    const ghCard = await screen.findByRole('article', { name: 'GitHub' });
    await within(ghCard).findByTestId('github-bot-policy-section');

    // Starts in allowlist mode with Switch controls (zero gray explanatory sub-lines)
    const allowlist = await within(ghCard).findByTestId('github-bot-allowlist');
    const researcherId = backend.botIdByHandle('Researcher') ?? 'bot_3';
    const researcherSwitch = within(allowlist).getByTestId(
      `github-bot-acl-switch-${researcherId}`,
    );
    expect(researcherSwitch).toHaveAttribute('data-state', 'unchecked');

    await user.click(researcherSwitch);
    await waitFor(() => {
      expect(backend.githubPolicy.allowed_bot_ids).toContain(researcherId);
    });

    // Switch to All bots hides the per-bot switch list and persists PUT /v1/connectors/github/policy
    await user.click(within(ghCard).getByTestId('github-policy-mode-all'));
    await waitFor(() => {
      expect(backend.githubPolicy.mode).toBe('all');
    });
    expect(within(ghCard).queryByTestId('github-bot-allowlist')).toBeNull();

    // Audit table renders seeded rows and filters by outcome ('denied')
    const auditSection = within(ghCard).getByTestId(
      'github-audit-logs-section',
    );
    await waitFor(() => {
      expect(
        within(auditSection).getAllByTestId('github-audit-row'),
      ).toHaveLength(3);
    });
    await user.click(
      within(auditSection).getByTestId('github-audit-filter-denied'),
    );
    await waitFor(() => {
      const rows = within(auditSection).getAllByTestId('github-audit-row');
      expect(rows).toHaveLength(1);
      expect(rows[0]).toHaveTextContent('pr-comment');
      expect(rows[0]).toHaveTextContent('已拦截');
    });
  });

  it('keeps allowlist fail-closed (empty array) when switching from All bots to Selected bots with no pre-allowed bots', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.githubPolicy = { mode: 'all', allowed_bot_ids: [] };
    renderWithProviders(<ConnectorsView />, {
      shell: createTestShell(backend),
    });

    await screen.findByRole('article', { name: '飞书' });
    await user.click(screen.getByRole('button', { name: '添加连接器' }));
    await user.click(await screen.findByRole('menuitem', { name: 'GitHub' }));

    const ghCard = await screen.findByRole('article', { name: 'GitHub' });
    await within(ghCard).findByTestId('github-bot-policy-section');

    await user.click(
      within(ghCard).getByTestId('github-policy-mode-allowlist'),
    );
    await waitFor(() => {
      expect(backend.githubPolicy).toEqual({
        mode: 'allowlist',
        allowed_bot_ids: [],
      });
    });
    const allowlist = await within(ghCard).findByTestId('github-bot-allowlist');
    const switches = within(allowlist).getAllByRole('switch');
    expect(switches.length).toBeGreaterThan(0);
    for (const sw of switches) {
      expect(sw).toHaveAttribute('data-state', 'unchecked');
    }
  });
});
