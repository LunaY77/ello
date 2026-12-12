import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { AgentsSection } from './AgentsSection';
import { validateConnectionUrl } from './connection-validation';
import { ConnectionSection } from './ConnectionSection';
import { EnginesSection } from './EnginesSection';
import { ModelsSection } from './ModelsSection';
import { SettingsPage } from './SettingsPage';
import { StatusSection } from './StatusSection';

import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function render(ui: React.ReactElement, backend = new FakeBackend()) {
  return renderWithProviders(ui, {
    gate: true,
    shell: createTestShell(backend),
  });
}

describe('Bots overview page (AgentsSection)', () => {
  it('lists all first-class bots without raw IDs or @ prefixes, navigates on click, and renders real Skills tab', async () => {
    const user = userEvent.setup();
    render(<AgentsSection />);

    const list = await screen.findByRole('list', { name: 'Bot 列表' });
    const cards = within(list).getAllByRole('listitem');
    expect(cards.length).toBeGreaterThanOrEqual(3);
    const firstCard = cards[0];
    if (!firstCard) throw new Error('expected at least one bot card');
    expect(firstCard.getAttribute('aria-label')).toBe('Dev Lead');
    expect(within(firstCard).getByText('Dev Lead')).toBeInTheDocument();
    expect(within(firstCard).getByText('启用中')).toBeInTheDocument();
    expect(within(firstCard).queryByText('不可变 ID')).toBeNull();
    expect(firstCard.textContent).not.toContain('@dev-lead');

    // Switch to Skills tab -> renders real GET /v1/skills catalog
    await user.click(screen.getByTestId('agents-subtab-skills'));
    expect(
      await screen.findByRole('list', { name: 'Skills 列表' }),
    ).toBeInTheDocument();
  });

  it('shows empty state when no bots exist', async () => {
    const backend = new FakeBackend();
    backend.bots = [];
    render(<AgentsSection />, backend);
    expect(
      await screen.findByText('控制面尚未创建任何 Bot。'),
    ).toBeInTheDocument();
  });

  it('shows a failed read with retry button', async () => {
    const failing = new FakeBackend();
    for (let i = 0; i < 20; i += 1) {
      failing.failNext((request) => request.path === '/v1/bots', 'network');
    }
    render(<AgentsSection />, failing);
    await waitFor(() => {
      expect(screen.getByText('读取 Bot 列表失败。')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
    });
  });
});

describe('Model catalog page (ModelsSection)', () => {
  it('renders dynamically probed harnesses and models from GET /v1/harnesses', async () => {
    render(<ModelsSection />);
    expect(await screen.findByText('已探测引擎数')).toBeInTheDocument();
    const list = await screen.findByRole('list', { name: '可用模型' });
    const items = within(list).getAllByRole('listitem');
    expect(items.length).toBeGreaterThan(0);
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('shows empty message when no models are probed', async () => {
    const backend = new FakeBackend();
    backend.harnesses = backend.harnesses.map((h) => ({ ...h, models: [] }));
    render(<ModelsSection />, backend);
    expect(await screen.findByText('暂无探测到的模型。')).toBeInTheDocument();
  });
});

describe('Shell status page (StatusSection)', () => {
  it('shows healthy control plane status and observability export info', async () => {
    render(<StatusSection />);
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
    expect(screen.getByText('2.0.0-fake')).toBeInTheDocument();
    expect(screen.getByText('正常 (WAL)')).toBeInTheDocument();
  });

  it('lists degradation reasons when db_ok is false', async () => {
    const backend = new FakeBackend();
    backend.degradedHealth = true;
    render(<StatusSection />, backend);
    const section = await screen.findByRole('region', { name: '异常项' });
    expect(within(section).getByText('控制面数据库异常')).toBeInTheDocument();
  });

  it('says when the shell is not reachable', async () => {
    const backend = new FakeBackend();
    backend.mode = 'down';
    renderWithProviders(<StatusSection />, { shell: createTestShell(backend) });
    expect(
      await screen.findByText('现在没有连上服务，读不到它的状态。'),
    ).toBeInTheDocument();
  });
  it('distinguishes Electron desktop shell from Web mode when desktop_host_online is false and omits $ELLO_HOME path', async () => {
    const prevBridge = (window as { elloDesktop?: unknown }).elloDesktop;
    (window as { elloDesktop?: unknown }).elloDesktop = { isElectron: true };
    try {
      render(<StatusSection />);
      expect(
        await screen.findByText(
          'Electron 桌面壳已运行 · 远端 Host Bridge 未连接',
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText(/纯 Web 模式/)).toBeNull();
      expect(screen.queryByText(/\$ELLO_HOME\/config\.toml/)).toBeNull();
    } finally {
      (window as { elloDesktop?: unknown }).elloDesktop = prevBridge;
    }
  });
});

describe('SettingsPage full-page framework', () => {
  it('opens on the requested tab, switches tabs cleanly, and introduces zero nested <main> landmarks', async () => {
    const user = userEvent.setup();
    getOverlaysActions().setSettingsTab('agents');
    render(<SettingsPage viewportWidthOverride={1280} />);
    expect(
      await screen.findByRole('tab', { name: 'Bots 与技能', selected: true }),
    ).toBeInTheDocument();
    expect(document.querySelectorAll('main')).toHaveLength(0);
    await user.click(screen.getByRole('tab', { name: '模型配置' }));
    expect(getOverlaysState().settingsTab).toBe('models');
    expect(
      await screen.findByText(
        '由控制面按 Harness 动态探测的可用模型目录与能力矩阵。',
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: '服务状态' }));
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
  });
});

describe('C31 technical sections unification', () => {
  it('truncates long model lists at 5 items and expands smoothly on demand', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const firstHarness = backend.harnesses[0];
    if (!firstHarness) throw new Error('expected at least one harness');
    backend.harnesses = [
      {
        ...firstHarness,
        models: Array.from({ length: 8 }, (_, idx) => ({
          model_id: `model-${idx + 1}`,
          display_name: `Model ${idx + 1}`,
          available: idx !== 7,
          context_window: 200_000,
          effort_levels: ['medium'],
          fast: false,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
        })),
      },
    ];

    render(<ModelsSection />, backend);
    const list = await screen.findByRole('list', { name: '可用模型' });
    const container = list.closest('[data-slot="collapsible-settings-list"]');
    if (!container) throw new Error('missing collapsible-settings-list');
    expect(within(list).getAllByRole('listitem')).toHaveLength(5);
    expect(
      within(container as HTMLElement).getAllByRole('listitem'),
    ).toHaveLength(5);

    const overflowRegion = screen.getByTestId('models-overflow');
    expect(overflowRegion).toHaveAttribute('data-open', 'false');
    expect(overflowRegion.className).toContain('grid-rows-[0fr]');
    expect(overflowRegion.hasAttribute('inert')).toBe(true);
    // 折叠态溢出项不挂在主 divide-y <ul> 内，彻底杜绝 Tailwind v4 border-bottom 堆叠出百像素实体灰块
    expect(overflowRegion.querySelectorAll('li')).toHaveLength(0);

    const toggle = screen.getByTestId('models-toggle');
    expect(toggle).toHaveTextContent('展开其余 3 项');
    await user.click(toggle);
    expect(overflowRegion).toHaveAttribute('data-open', 'true');
    expect(
      within(container as HTMLElement).getAllByRole('listitem'),
    ).toHaveLength(8);
    expect(toggle).toHaveTextContent('收起');
  });

  it('keeps zero collapsed border stack when 138 models overflow', async () => {
    const backend = new FakeBackend();
    const firstHarness = backend.harnesses[0];
    if (!firstHarness) throw new Error('expected at least one harness');
    backend.harnesses = [
      {
        ...firstHarness,
        models: Array.from({ length: 138 }, (_, idx) => ({
          model_id: `claude-bulk-${idx + 1}`,
          display_name: `Claude Bulk ${idx + 1}`,
          available: true,
          context_window: 200_000,
          effort_levels: ['medium'],
          fast: false,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
        })),
      },
    ];

    render(<ModelsSection />, backend);
    const list = await screen.findByRole('list', { name: '可用模型' });
    // 主 divide-y 列表仅保留前 5 项，绝不渲染 133 个折叠态 <li> 堆叠 1px border-bottom
    expect(list.querySelectorAll('li')).toHaveLength(5);
    const overflowRegion = screen.getByTestId('models-overflow');
    expect(overflowRegion).toHaveAttribute('data-open', 'false');
    expect(overflowRegion.querySelectorAll('li')).toHaveLength(0);
    expect(screen.getByTestId('models-toggle')).toHaveTextContent(
      '展开其余 133 项',
    );
  });

  it('validates connection URL and token with aria-invalid', async () => {
    const user = userEvent.setup();
    expect(validateConnectionUrl('ftp://bad')).toContain('http://');
    expect(validateConnectionUrl('https://ello.example.com')).toBeNull();

    render(<ConnectionSection />);
    const urlInput = await screen.findByLabelText('服务端地址');
    await user.clear(urlInput);
    await user.type(urlInput, 'not-a-url');
    await user.click(screen.getByRole('button', { name: '测试并连接' }));

    expect(urlInput).toHaveAttribute('aria-invalid', 'true');
    expect(screen.getByLabelText('访问 Token')).toHaveAttribute(
      'aria-invalid',
      'true',
    );
    expect(screen.getByText('请填写访问 Token')).toBeInTheDocument();
  });

  it('shows inline retry when engine probe fails', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.failNext((req) => req.path === '/v1/harnesses/probe', 'network');

    render(<EnginesSection />, backend);
    await user.click(
      await screen.findByRole('button', { name: '重新探测引擎' }),
    );
    expect(await screen.findByText('重新探测引擎失败')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
  });

  it('displays Antigravity signed-out state with Google sign-in card and ToS breaker reset action', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: false,
      auth_mode: 'unknown',
      flow: null,
    };
    backend.harnesses = backend.harnesses.map((h) =>
      h.harness_id === 'agy'
        ? {
            ...h,
            healthy: false,
            authenticated: false,
            circuit_breaker: {
              state: 'open',
              blocked_attempts: 1,
              error_code: 'HARNESS_TOS_SUSPENDED',
              reason: '403 TOS_VIOLATION',
              tripped_at: '2026-12-12T09:50:00.000Z',
              appeal_url: null,
            },
          }
        : h,
    );

    render(<EnginesSection />, backend);

    const agyRow = await screen.findByTestId('engine-row-agy');
    expect(await within(agyRow).findByText('ToS 熔断')).toBeInTheDocument();

    // Reset ToS circuit breaker -> POST /v1/harnesses/agy/circuit-breaker/reset
    await user.click(screen.getByTestId('agy-reset-breaker-btn'));
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path === '/v1/harnesses/agy/circuit-breaker/reset',
      ),
    ).toBe(true);
    expect(await within(agyRow).findByText('未登录')).toBeInTheDocument();

    // Start Google sign-in inline and verify code
    await user.click(screen.getByTestId('agy-engines-signin-btn'));
    const codeInput = await screen.findByTestId('agy-signin-code-input');
    await user.type(codeInput, '4/0AeanS0_engines_ok');
    await user.click(screen.getByTestId('agy-signin-submit-code'));

    expect(await within(agyRow).findByText('已登录')).toBeInTheDocument();
    expect(
      within(agyRow).getByTestId('agy-engines-switch-btn'),
    ).toBeInTheDocument();
  });

  it('keeps Google sign-in button available when AGY authenticated state is null/unknown', async () => {
    const backend = new FakeBackend();
    backend.agyAuthStatus = {
      authenticated: null,
      auth_mode: 'unknown',
      flow: null,
    };
    backend.harnesses = backend.harnesses.map((h) =>
      h.harness_id === 'agy' ? { ...h, authenticated: null } : h,
    );

    render(<EnginesSection />, backend);

    const agyRow = await screen.findByTestId('engine-row-agy');
    expect(
      await within(agyRow).findByTestId('agy-engines-signin-btn'),
    ).toBeInTheDocument();
  });
});
