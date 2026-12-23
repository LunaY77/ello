import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactElement } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  LiveProviderQuota,
  ProviderQuotaApiProvider,
} from './LiveProviderQuota';

import { ApiClient } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';

const BASE_URL = 'http://127.0.0.1:8765';
const CJK_RE = /[\u4e00-\u9fff]/;

function createLiveHarness() {
  const backend = new FakeBackend();
  const api = new ApiClient(
    { baseUrl: BASE_URL, token: backend.token },
    backend.fetch,
  );
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        gcTime: 0,
      },
    },
  });
  return { backend, api, queryClient };
}

function renderWithQueryClient(ui: ReactElement, queryClient: QueryClient) {
  return render(
    <QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>,
  );
}

describe('LiveProviderQuota', () => {
  const activeClients: QueryClient[] = [];

  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = '';
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  afterEach(() => {
    for (const client of activeClients.splice(0)) {
      client.clear();
    }
    resetOverlaysState();
  });

  it('wires live AGY quota pools, real 24h metered engines without fake progress bars, and manual refresh', async () => {
    const user = userEvent.setup();
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);

    const nowMs = Date.parse(backend.agyQuota.fetched_at ?? '');

    renderWithQueryClient(
      <LiveProviderQuota
        api={api}
        activeProviderId="claude"
        nowMsOverride={nowMs}
      />,
      queryClient,
    );

    // 活跃会话 Claude 在全健康态下展示真实 24h 费用与 +3 其余供应商
    await waitFor(() => {
      const trigger = screen.getByTestId('provider-quota-trigger-expanded');
      expect(trigger).toHaveAttribute('data-quota-provider', 'claude');
      expect(trigger).toHaveTextContent('$0.92');
    });
    expect(
      screen.getByTestId('provider-quota-additional-count'),
    ).toHaveTextContent('+3');

    // 打开 Popover 校验真实接口调用与各供应商渲染
    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    const dialog = await screen.findByRole('dialog', { name: '模型额度' });
    expect(dialog).toBeInTheDocument();

    expect(
      backend.requests.some(
        (r) => r.method === 'GET' && r.path === '/v1/harnesses',
      ),
    ).toBe(true);
    expect(
      backend.requests.some(
        (r) => r.method === 'GET' && r.path === '/v1/harnesses/agy/quota',
      ),
    ).toBe(true);
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'GET' &&
          r.path === '/v1/usage' &&
          r.query.get('window') === '24h',
      ),
    ).toBe(true);

    // AGY 展示真实剩余百分比（Gemini 78% left、Claude 92% left）
    expect(screen.getByTestId('quota-pct-agy-gemini-weekly')).toHaveTextContent(
      '78%',
    );
    expect(screen.getByTestId('quota-pct-agy-claude-5h')).toHaveTextContent(
      '92%',
    );

    // Claude / Codex / Ello（native）全部为 metered，严禁渲染假百分比进度条
    const claudeSection = screen.getByTestId('provider-section-claude');
    expect(claudeSection).toHaveAttribute('data-billing-kind', 'metered');
    expect(within(claudeSection).queryByRole('progressbar')).toBeNull();
    expect(claudeSection).toHaveTextContent('$0.92');
    expect(claudeSection).toHaveTextContent('近 24h 已用');

    const codexSection = screen.getByTestId('provider-section-codex');
    expect(codexSection).toHaveAttribute('data-billing-kind', 'metered');
    expect(within(codexSection).queryByRole('progressbar')).toBeNull();
    expect(codexSection).toHaveTextContent('$0.18');

    const nativeSection = screen.getByTestId('provider-section-native');
    expect(nativeSection).toHaveAttribute('data-billing-kind', 'metered');
    expect(within(nativeSection).queryByRole('progressbar')).toBeNull();
    expect(nativeSection).toHaveTextContent('近 24h 暂无用量');

    // 更新后端快照并点击手动刷新 -> POST /v1/harnesses/agy/quota/refresh
    backend.agyQuota = {
      ...backend.agyQuota,
      buckets: backend.agyQuota.buckets.map((bucket) =>
        bucket.id === 'gemini-weekly'
          ? { ...bucket, used_percent: 45, remaining_fraction: 0.55 }
          : bucket,
      ),
    };

    await user.click(screen.getByTestId('provider-quota-refresh-all'));

    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) =>
            r.method === 'POST' && r.path === '/v1/harnesses/agy/quota/refresh',
        ),
      ).toBe(true);
      expect(
        screen.getByTestId('quota-pct-agy-gemini-weekly'),
      ).toHaveTextContent('55%');
    });
  });

  it('auto-escalates AGY rate_limited state above a healthy active provider while preserving healthy sibling pools', async () => {
    const user = userEvent.setup();
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);

    const nowMs = Date.parse(backend.agyQuota.fetched_at ?? '');
    backend.agyQuota = {
      ...backend.agyQuota,
      status: 'rate_limited',
      most_constrained_percent: 100,
      buckets: backend.agyQuota.buckets.map((bucket) =>
        bucket.id === 'claude-5h'
          ? { ...bucket, used_percent: 100, remaining_fraction: 0 }
          : bucket,
      ),
    };

    renderWithQueryClient(
      <LiveProviderQuota
        api={api}
        activeProviderId="claude"
        nowMsOverride={nowMs}
      />,
      queryClient,
    );

    await waitFor(() => {
      const trigger = screen.getByTestId('provider-quota-trigger-expanded');
      expect(trigger).toHaveAttribute('data-quota-provider', 'agy');
      expect(trigger).toHaveAttribute('data-quota-severity', 'critical');
      expect(trigger).toHaveTextContent('已达上限');
    });

    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    await screen.findByRole('dialog', { name: '模型额度' });

    expect(screen.getByTestId('quota-pct-agy-claude-5h')).toHaveTextContent(
      '0%',
    );
    expect(screen.getByTestId('quota-bar-agy-claude-5h')).toHaveAttribute(
      'data-severity',
      'critical',
    );
    // 同供应商其他健康模型池保留真实余量 78%
    expect(screen.getByTestId('quota-pct-agy-gemini-weekly')).toHaveTextContent(
      '78%',
    );
    expect(screen.getByTestId('quota-bar-agy-gemini-weekly')).toHaveAttribute(
      'data-severity',
      'healthy',
    );
  });

  it('shows AGY signed-out guidance and triggers Google OAuth login plus provider settings callback', async () => {
    const user = userEvent.setup();
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);
    const onOpenProviderSettings = vi.fn();

    backend.agyAuthStatus = {
      authenticated: false,
      auth_mode: 'personal_subscription',
      flow: null,
    };
    backend.agyQuota = {
      status: 'missing_credentials',
      fetched_at: backend.agyQuota.fetched_at,
      stale: false,
      error_message: null,
      most_constrained_percent: null,
      buckets: [],
    };

    renderWithQueryClient(
      <LiveProviderQuota
        api={api}
        activeProviderId="agy"
        onOpenProviderSettings={onOpenProviderSettings}
      />,
      queryClient,
    );

    await waitFor(() => {
      const trigger = screen.getByTestId('provider-quota-trigger-expanded');
      expect(trigger).toHaveAttribute('data-quota-provider', 'agy');
      expect(trigger).toHaveTextContent('未登录');
    });

    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    await screen.findByRole('dialog', { name: '模型额度' });

    const agySection = screen.getByTestId('provider-section-agy');
    expect(agySection).toHaveAttribute('data-billing-kind', 'unauthenticated');

    await user.click(screen.getByTestId('provider-signin-agy'));

    await waitFor(() => {
      expect(
        backend.requests.some(
          (r) =>
            r.method === 'POST' && r.path === '/v1/harnesses/agy/auth/login',
        ),
      ).toBe(true);
    });
    expect(onOpenProviderSettings).toHaveBeenCalledWith('agy');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('preserves cached AGY bars on refresh failure and clears the stale strip after retry succeeds', async () => {
    const user = userEvent.setup();
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);
    const nowMs = Date.parse(backend.agyQuota.fetched_at ?? '');

    renderWithQueryClient(
      <LiveProviderQuota api={api} nowMsOverride={nowMs} />,
      queryClient,
    );

    await waitFor(() => {
      expect(
        screen.getByTestId('provider-quota-trigger-expanded'),
      ).toHaveTextContent('剩余 78%');
    });

    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    await screen.findByRole('dialog', { name: '模型额度' });

    backend.failNext(
      (req) =>
        req.method === 'POST' && req.path === '/v1/harnesses/agy/quota/refresh',
      'network',
    );

    await user.click(screen.getByTestId('provider-quota-refresh-all'));

    const errorStrip = await screen.findByTestId('provider-error-strip-agy');
    expect(errorStrip).toBeInTheDocument();
    // 刷新失败后仍保留旧进度条
    expect(screen.getByTestId('quota-pct-agy-gemini-weekly')).toHaveTextContent(
      '78%',
    );

    await user.click(screen.getByTestId('provider-retry-agy'));

    await waitFor(() => {
      expect(screen.queryByTestId('provider-error-strip-agy')).toBeNull();
    });
  });

  it('renders an honest empty state and skips AGY quota polling when no providers are installed or active', async () => {
    const user = userEvent.setup();
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);

    backend.harnesses = backend.harnesses.map((h) => ({
      ...h,
      installed: false,
      healthy: false,
    }));
    backend.agyQuota = {
      status: 'unavailable',
      fetched_at: null,
      stale: false,
      error_message: null,
      most_constrained_percent: null,
      buckets: [],
    };

    // 返回空 24h usage 账本
    const emptyUsageApi = {
      listHarnesses: api.listHarnesses,
      getAgyQuota: api.getAgyQuota,
      refreshAgyQuota: api.refreshAgyQuota,
      getAgyAuthStatus: api.getAgyAuthStatus,
      startAgyAuthLogin: api.startAgyAuthLogin,
      getUsage: vi.fn(async () => ({
        ...(await api.getUsage({ window: '24h' })),
        by_harness: [],
        total_tokens: 0,
        cost_usd_est: 0,
        run_count: 0,
      })),
    };

    renderWithQueryClient(
      <LiveProviderQuota api={emptyUsageApi} />,
      queryClient,
    );

    await waitFor(() => {
      expect(
        screen.getByTestId('provider-quota-trigger-expanded'),
      ).toHaveTextContent('未配置供应商');
    });

    // AGY 未安装时绝不轮询 AGY 额度接口
    expect(
      backend.requests.some((r) => r.path === '/v1/harnesses/agy/quota'),
    ).toBe(false);

    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    expect(await screen.findByTestId('provider-quota-empty')).toHaveTextContent(
      '暂未配置可用模型供应商。',
    );
  });

  it('supports collapsed sidebar mode via ProviderQuotaApiProvider, default routes, and symmetrical nativeBrowserOcclusion cleanup', async () => {
    const user = userEvent.setup();
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);
    const nowMs = Date.parse(backend.agyQuota.fetched_at ?? '');

    const { unmount } = renderWithQueryClient(
      <ProviderQuotaApiProvider api={api}>
        <LiveProviderQuota collapsed nowMsOverride={nowMs} />
      </ProviderQuotaApiProvider>,
      queryClient,
    );

    await waitFor(() => {
      const collapsedTrigger = screen.getByTestId(
        'provider-quota-trigger-collapsed',
      );
      expect(collapsedTrigger).toHaveAttribute('data-quota-provider', 'agy');
      expect(collapsedTrigger).toHaveTextContent('78%');
    });

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('provider-quota-trigger-collapsed'));
    await screen.findByRole('dialog', { name: '模型额度' });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // 默认「完整用量」跳 /settings?section=usage 并对称释放遮罩
    await user.click(screen.getByTestId('provider-quota-open-usage'));
    expect(window.location.hash).toBe('#/settings?section=usage');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 再次打开后点「管理供应商」默认切到 engines 设置
    await user.click(screen.getByTestId('provider-quota-trigger-collapsed'));
    await screen.findByRole('dialog', { name: '模型额度' });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('provider-quota-manage-providers'));
    expect(getOverlaysState().settingsTab).toBe('engines');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 展开态直接 unmount，遮罩计数必须严格归零
    await user.click(screen.getByTestId('provider-quota-trigger-collapsed'));
    await screen.findByRole('dialog', { name: '模型额度' });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders zero Chinese characters anywhere in English locale across trigger and Popover', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);
    const nowMs = Date.parse(backend.agyQuota.fetched_at ?? '');

    const { container } = renderWithQueryClient(
      <LiveProviderQuota
        api={api}
        activeProviderId="claude"
        nowMsOverride={nowMs}
      />,
      queryClient,
    );

    await waitFor(() => {
      expect(
        screen.getByTestId('provider-quota-trigger-expanded'),
      ).toHaveTextContent('$0.92');
    });

    await user.click(screen.getByTestId('provider-quota-trigger-expanded'));
    const dialog = await screen.findByRole('dialog', {
      name: 'Provider Quotas',
    });

    expect(dialog).toHaveTextContent('Provider Quotas');
    expect(dialog).toHaveTextContent('Personal · 24h metered');
    expect(dialog).toHaveTextContent('No usage in 24h');
    expect(dialog).toHaveTextContent('Full usage');
    expect(dialog).toHaveTextContent('Providers');
    expect(CJK_RE.test(container.textContent)).toBe(false);
    expect(CJK_RE.test(dialog.textContent)).toBe(false);
  });
});
