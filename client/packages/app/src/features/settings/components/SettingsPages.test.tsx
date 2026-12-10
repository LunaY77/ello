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
  it('lists all first-class bots with immutable ID, harness, and runtime summary', async () => {
    render(<AgentsSection />);

    const list = await screen.findByRole('list', { name: 'Bot 列表' });
    const cards = within(list).getAllByRole('listitem');
    expect(cards.length).toBeGreaterThanOrEqual(3);
    const firstCard = cards[0];
    if (!firstCard) throw new Error('expected at least one bot card');
    expect(firstCard.getAttribute('aria-label')).toBe('@dev-lead');
    expect(within(firstCard).getByText('@dev-lead')).toBeInTheDocument();
    expect(within(firstCard).getByText('启用中')).toBeInTheDocument();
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
});

describe('SettingsPage full-page framework', () => {
  it('opens on the requested tab and switches tabs cleanly', async () => {
    const user = userEvent.setup();
    getOverlaysActions().setSettingsTab('agents');
    render(<SettingsPage viewportWidthOverride={1280} />);
    expect(
      await screen.findByRole('tab', { name: 'Agents', selected: true }),
    ).toBeInTheDocument();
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
    expect(within(list).getAllByRole('listitem')).toHaveLength(5);

    const toggle = screen.getByTestId('models-toggle');
    expect(toggle).toHaveTextContent('展开其余 3 项');
    await user.click(toggle);
    expect(within(list).getAllByRole('listitem')).toHaveLength(8);
    expect(toggle).toHaveTextContent('收起');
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
});
