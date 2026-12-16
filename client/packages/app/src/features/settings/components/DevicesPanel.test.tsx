import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';

import { AddDeviceModal } from './AddDeviceModal';
import { ConnectionSection } from './ConnectionSection';

import { b64urlEncodeNoPad } from '@/features/connection';
import type { PairingCodeResponse } from '@/lib/api';
import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions, resetPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
  TEST_BASE_URL,
} from '@/testing/RenderWithProviders';

function createSeedBackend(): FakeBackend {
  const backend = new FakeBackend();
  const nowIso = new Date().toISOString();
  backend.devices = [
    {
      id: 'dev_node_mac',
      name: 'MacBook Pro',
      role: 'execution_node',
      platform: 'macos',
      scopes: ['host:bridge'],
      token_prefix: '01MACNOD',
      host_id: 'macbook-pro',
      online: true,
      capabilities: [
        'macos_computer_use',
        'webview_browser',
        'local_shell',
        'docker_ops',
      ],
      created_at: nowIso,
      last_seen_at: nowIso,
      revoked_at: null,
    },
    {
      id: 'dev_client_self',
      name: 'Mac 桌面端',
      role: 'ui_client',
      platform: 'macos',
      scopes: ['api:read', 'api:write'],
      token_prefix: '01JW8MAB',
      host_id: null,
      online: true,
      capabilities: [],
      created_at: nowIso,
      last_seen_at: nowIso,
      revoked_at: null,
    },
    {
      id: 'dev_client_pixel',
      name: 'Pixel 9',
      role: 'ui_client',
      platform: 'android',
      scopes: ['api:read', 'api:write'],
      token_prefix: '01PIXEL9',
      host_id: null,
      online: true,
      capabilities: [],
      created_at: nowIso,
      last_seen_at: nowIso,
      revoked_at: null,
    },
  ];
  backend.hosts = [
    {
      host_id: 'macbook-pro',
      connection_id: 'conn_mac_1',
      capabilities: ['webview_browser', 'macos_computer_use'],
      lease: {},
      connected_at: nowIso,
      last_heartbeat_at: nowIso,
      healthy: true,
      node_kind: 'desktop',
      transport: 'ws',
      active_jobs: 0,
      lease_epoch: 1,
    },
  ];
  return backend;
}

describe('DevicesPanel & AddDeviceModal & ConnectionSection (RFC-3A Wave 3)', () => {
  afterEach(() => {
    resetPrefsState();
  });

  it('renders execution nodes with capability overflow +N, protects current client from self-revoke, revokes peers, and auto-refreshes via SSE', async () => {
    const user = userEvent.setup();
    const backend = createSeedBackend();
    const shell = createTestShell(backend);
    shell.credentials.tokens.set(TEST_BASE_URL, backend.token);

    getPrefsActions().upsertHostProfile(
      {
        id: 'host_win_brain',
        name: 'Windows 主脑',
        source: 'paired',
        baseUrl: TEST_BASE_URL,
        deviceId: 'dev_client_self',
        deviceName: 'Mac 桌面端',
      },
      { activate: true },
    );

    renderWithProviders(<ConnectionSection />, {
      gate: true,
      shell,
      connection: {
        source: 'paired',
        baseUrl: TEST_BASE_URL,
        profileId: 'host_win_brain',
        name: 'Windows 主脑',
        deviceId: 'dev_client_self',
      },
    });

    // 执行节点能力标签溢出 > 3 折叠为 +1
    const nodeRow = await screen.findByTestId('device-node-row-dev_node_mac');
    expect(within(nodeRow).getByText('MacBook Pro')).toBeInTheDocument();
    expect(
      within(nodeRow).getByTestId('device-caps-overflow-dev_node_mac'),
    ).toHaveTextContent('+1');

    // 本机客户端标注「当前」徽标且无吊销按钮（防误删自己）
    const selfRow = screen.getByTestId('device-client-row-dev_client_self');
    expect(
      within(selfRow).getByTestId('device-current-badge-dev_client_self'),
    ).toHaveTextContent('当前');
    expect(within(selfRow).queryByRole('button', { name: '吊销' })).toBeNull();

    // 吊销另一台设备 Pixel 9
    await user.click(screen.getByTestId('device-revoke-btn-dev_client_pixel'));
    await waitFor(() => {
      expect(
        screen.queryByTestId('device-client-row-dev_client_pixel'),
      ).toBeNull();
    });
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'DELETE' && r.path === '/v1/devices/dev_client_pixel',
      ),
    ).toBe(true);

    // 模拟 Global SSE device.created 到达 -> 列表自动刷新展示新设备
    const nowIso = new Date().toISOString();
    backend.devices.push({
      id: 'dev_client_ipad',
      name: 'iPad Pro',
      role: 'ui_client',
      platform: 'web',
      scopes: ['api:read', 'api:write'],
      token_prefix: '01IPADPR',
      host_id: null,
      online: true,
      capabilities: [],
      created_at: nowIso,
      last_seen_at: nowIso,
      revoked_at: null,
    });
    act(() => {
      backend.emitDeviceEvent('dev_client_ipad', 'created', {
        device_id: 'dev_client_ipad',
        name: 'iPad Pro',
        role: 'ui_client',
      });
    });

    expect(
      await screen.findByTestId('device-client-row-dev_client_ipad'),
    ).toBeInTheDocument();
  });

  it('opens AddDeviceModal with occlusion symmetry, renders white QR SVG, revokes old code on role switch and unconsumed close, and handles SSE consumption', async () => {
    const user = userEvent.setup();
    const backend = createSeedBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<ConnectionSection />, { gate: true, shell });

    const beforeOcclusion = getOverlaysState().nativeBrowserOccludedCount;
    await user.click(await screen.findByTestId('devices-add-btn'));

    // 打开弹窗 -> 遮挡计数 +1，自动签发客户端配对码并渲染白底 SVG QR
    expect(await screen.findByTestId('add-device-modal')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(
      beforeOcclusion + 1,
    );
    expect(await screen.findByTestId('add-device-qr-svg')).toBeInTheDocument();
    expect(screen.getByTestId('add-device-qr-frame').className).toContain(
      'bg-white',
    );
    expect(screen.getByTestId('add-device-uri-text')).toHaveTextContent(
      'ello://pair?v=1&',
    );
    expect(screen.getByTestId('add-device-uri-text')).toHaveTextContent(
      '&r=u&',
    );

    // 切换到「执行节点」-> 自动作废旧配对码 pair_fake_1 并签发 r=n 新码 pair_fake_2
    await user.click(screen.getByTestId('add-device-role-node'));
    await waitFor(() => {
      expect(backend.revokedPairIds).toContain('pair_fake_1');
    });
    await waitFor(() => {
      expect(screen.getByTestId('add-device-uri-text')).toHaveTextContent(
        '&r=n&',
      );
    });

    // 关闭未消费弹窗 -> 自动作废 pair_fake_2 并归零遮挡计数
    await user.click(screen.getByTestId('add-device-done-btn'));
    await waitFor(() => {
      expect(screen.queryByTestId('add-device-modal')).toBeNull();
    });
    expect(backend.revokedPairIds).toContain('pair_fake_2');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeOcclusion);

    // 再次打开弹窗并收到 Global SSE device.created -> 自动切成功态且关闭时不误作废已消费码
    await user.click(screen.getByTestId('devices-add-btn'));
    expect(await screen.findByTestId('add-device-qr-svg')).toBeInTheDocument();
    act(() => {
      backend.emitDeviceEvent('dev_new_phone', 'created', {
        device_id: 'dev_new_phone',
        name: 'Pixel 10',
        role: 'ui_client',
        pair_id: 'pair_fake_3',
      });
    });

    expect(
      await screen.findByTestId('add-device-paired-success'),
    ).toHaveTextContent('Pixel 10');

    const revokedCountBeforeDone = backend.revokedPairIds.length;
    await user.click(screen.getByTestId('add-device-done-btn'));
    await waitFor(() => {
      expect(screen.queryByTestId('add-device-modal')).toBeNull();
    });
    expect(backend.revokedPairIds.length).toBe(revokedCountBeforeDone);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeOcclusion);
  });

  it('constrains AddDeviceModal grid width and truncates 220+ char unbreakable pairing URIs without overflowing the 396px dialog', async () => {
    const longEndpoint =
      'https://ello-brain-prod-us-west-01.tail9a8b7c.ts.net:18805/api/v1/workspaces/primary-desktop-host';
    const longUri = `ello://pair?v=1&e=${b64urlEncodeNoPad(new TextEncoder().encode(longEndpoint))}&c=LongUnbreakablePairCode1234567890ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789&fp=8aF9c2E1xYw&r=u&x=4102444800`;
    expect(longUri.length).toBeGreaterThanOrEqual(220);
    expect(longUri).not.toMatch(/\s/);

    const overrideCode: PairingCodeResponse = {
      pair_id: 'pair_long_uri',
      uri: longUri,
      code_preview: 'Long...6789',
      role: 'ui_client',
      label: null,
      transport_hint: 'direct',
      expires_at: '2026-12-13T12:04:59.000Z',
    };

    const backend = createSeedBackend();
    const shell = createTestShell(backend);

    renderWithProviders(
      <AddDeviceModal
        open
        onOpenChange={() => undefined}
        initialCodeOverride={overrideCode}
        remainingSecondsOverride={299}
      />,
      { gate: true, shell },
    );

    const modal = await screen.findByTestId('add-device-modal');
    expect(modal.className).toContain('max-w-[396px]');
    expect(modal.className).toContain('grid-cols-[minmax(0,1fr)]');
    expect(modal.className).toContain('overflow-hidden');
    expect(modal.className).toContain('min-w-0');
    expect(modal.className).toContain('w-full');

    const roleGroup = screen.getByRole('group', { name: '设备角色' });
    expect(roleGroup.className).toContain('w-full');
    expect(roleGroup.className).toContain('min-w-0');

    const labelInput = screen.getByTestId('add-device-label-input');
    expect(labelInput.className).toContain('w-full');
    expect(labelInput.className).toContain('min-w-0');

    const qrStage = screen.getByTestId('add-device-qr-stage');
    expect(qrStage.className).toContain('w-full');
    expect(qrStage.className).toContain('min-w-0');
    expect(qrStage.className).toContain('overflow-hidden');

    const qrFrame = screen.getByTestId('add-device-qr-frame');
    expect(qrFrame.className).toContain('bg-white');
    expect(screen.getByTestId('add-device-qr-svg')).toBeInTheDocument();

    const uriBar = screen.getByTestId('add-device-uri-bar');
    expect(uriBar.className).toContain('w-full');
    expect(uriBar.className).toContain('min-w-0');
    expect(uriBar.className).toContain('overflow-hidden');

    const uriText = screen.getByTestId('add-device-uri-text');
    expect(uriText).toHaveTextContent(longUri);
    expect(uriText).toHaveAttribute('title', longUri);
    expect(uriText.className).toContain('min-w-0');
    expect(uriText.className).toContain('flex-1');
    expect(uriText.className).toContain('truncate');
    expect(uriText.className).toContain('w-0');

    const footer = screen.getByTestId('add-device-footer');
    expect(footer.className).toContain('w-full');
    expect(footer.className).toContain('min-w-0');
  });
});
