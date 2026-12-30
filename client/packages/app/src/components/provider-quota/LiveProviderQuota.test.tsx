import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactElement, ReactNode } from 'react';
import { toast } from 'sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  LiveProviderQuota,
  ProviderQuotaApiProvider,
} from './LiveProviderQuota';
import {
  PROVIDER_QUOTA_QUERY_KEYS,
  useLiveProviderQuota,
  type ProviderQuotaApiClient,
} from './use-live-provider-quota';

import { ApiClient, type AgyQuotaSnapshot } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions, resetPrefsState } from '@/store/prefs';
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
    window.sessionStorage.clear();
    window.location.hash = '';
    resetPrefsState();
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    for (const client of activeClients.splice(0)) {
      client.clear();
    }
    resetOverlaysState();
    resetPrefsState();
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

    // 默认「完整用量」导航至真实路径 /settings/usage 并对称释放遮罩
    await user.click(screen.getByTestId('provider-quota-open-usage'));
    expect(getOverlaysState().settingsTab).toBe('usage');
    expect(window.location.hash).toBe('#/settings/usage');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 再次打开后点「管理供应商」默认切到真实路径 /settings/engines
    await user.click(screen.getByTestId('provider-quota-trigger-collapsed'));
    await screen.findByRole('dialog', { name: '模型额度' });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('provider-quota-manage-providers'));
    expect(getOverlaysState().settingsTab).toBe('engines');
    expect(window.location.hash).toBe('#/settings/engines');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 展开态直接 unmount，遮罩计数必须严格归零
    await user.click(screen.getByTestId('provider-quota-trigger-collapsed'));
    await screen.findByRole('dialog', { name: '模型额度' });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('guards startAgyLogin against concurrent double clicks and suppresses error toasts after unmount', async () => {
    const { api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);
    const toastErrorSpy = vi.spyOn(toast, 'error').mockImplementation(() => '');

    let rejectLogin!: (reason?: unknown) => void;
    let loginSignal: AbortSignal | undefined;
    const startAgyAuthLogin = vi.fn(
      (_body?: unknown, signal?: AbortSignal) =>
        new Promise<Awaited<ReturnType<ApiClient['startAgyAuthLogin']>>>(
          (_resolve, reject) => {
            loginSignal = signal;
            rejectLogin = reject;
          },
        ),
    );

    const controlledApi: ProviderQuotaApiClient = {
      listHarnesses: api.listHarnesses,
      getAgyQuota: api.getAgyQuota,
      refreshAgyQuota: api.refreshAgyQuota,
      getAgyAuthStatus: api.getAgyAuthStatus,
      startAgyAuthLogin,
      getUsage: api.getUsage,
    };

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );

    const { result, unmount } = renderHook(
      () => useLiveProviderQuota({ api: controlledApi }),
      { wrapper },
    );

    await waitFor(() => {
      expect(result.current.loading).toBe(false);
    });

    // 同步并发连点：只发送一次 POST /v1/harnesses/agy/auth/login
    const p1 = result.current.signInProvider('agy');
    const p2 = result.current.signInProvider('agy');
    expect(startAgyAuthLogin).toHaveBeenCalledTimes(1);

    // 卸载时立即 abort 在途登录请求；随后旧 Promise 拒绝不得弹出 toast
    unmount();
    expect(loginSignal?.aborted).toBe(true);
    rejectLogin(new Error('network boom after unmount'));
    await Promise.all([p1, p2]);
    expect(toastErrorSpy).not.toHaveBeenCalled();
  });

  it('drops stale refresh responses on host switch, aborts old host request, and keeps new host unlocked', async () => {
    const hostA = createLiveHarness();
    const hostB = createLiveHarness();
    activeClients.push(hostA.queryClient);

    const hostAStamp = hostA.backend.agyQuota.fetched_at ?? '';
    hostB.backend.agyQuota = {
      ...hostB.backend.agyQuota,
      most_constrained_percent: 12,
      buckets: hostB.backend.agyQuota.buckets.map((bucket) =>
        bucket.id === 'gemini-weekly'
          ? { ...bucket, used_percent: 12, remaining_fraction: 0.88 }
          : bucket,
      ),
    };

    let resolveHostARefresh!: (snap: AgyQuotaSnapshot) => void;
    let hostASignal: AbortSignal | undefined;
    const hostARefreshMock = vi.fn(
      (signal?: AbortSignal) =>
        new Promise<AgyQuotaSnapshot>((resolve) => {
          hostASignal = signal;
          resolveHostARefresh = resolve;
        }),
    );

    const apiA: ProviderQuotaApiClient = {
      listHarnesses: hostA.api.listHarnesses,
      getAgyQuota: hostA.api.getAgyQuota,
      refreshAgyQuota: hostARefreshMock,
      getAgyAuthStatus: hostA.api.getAgyAuthStatus,
      startAgyAuthLogin: hostA.api.startAgyAuthLogin,
      getUsage: hostA.api.getUsage,
    };

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={hostA.queryClient}>
        {children}
      </QueryClientProvider>
    );

    const { result, rerender } = renderHook(
      ({ api }: { api: ProviderQuotaApiClient }) =>
        useLiveProviderQuota({ api }),
      { initialProps: { api: apiA }, wrapper },
    );

    await waitFor(() => {
      expect(result.current.loading).toBe(false);
    });

    let staleRefreshPromise!: Promise<void>;
    act(() => {
      staleRefreshPromise = result.current.refreshAll();
    });
    expect(result.current.refreshing).toBe(true);
    expect(hostARefreshMock).toHaveBeenCalledTimes(1);

    // 在 Host A 刷新尚未返回时切换到 Host B，并写入 Host B 的缓存快照
    hostA.queryClient.setQueryData(
      PROVIDER_QUOTA_QUERY_KEYS.agyQuota,
      hostB.backend.agyQuota,
    );
    rerender({ api: hostB.api });

    // Host A 的请求被中止，Host B 的刷新锁立刻复位可用
    expect(hostASignal?.aborted).toBe(true);
    expect(result.current.refreshing).toBe(false);

    // 即使 Host A 的迟到 Promise 带着旧数据回包，也严禁覆写 Host B 的缓存
    await act(async () => {
      resolveHostARefresh({
        status: 'ok',
        fetched_at: hostAStamp,
        stale: false,
        error_message: null,
        most_constrained_percent: 95,
        buckets: [
          {
            id: 'gemini-weekly',
            group: 'Gemini models',
            label: 'Weekly',
            window: 'weekly',
            window_minutes: 10080,
            remaining_fraction: 0.05,
            used_percent: 95,
            resets_at: null,
          },
        ],
      });
      await staleRefreshPromise;
    });

    const cachedAfterStale = hostA.queryClient.getQueryData<AgyQuotaSnapshot>(
      PROVIDER_QUOTA_QUERY_KEYS.agyQuota,
    );
    expect(cachedAfterStale?.buckets[0]?.used_percent).toBe(12);

    // Host B 可以立即执行自己的刷新而不受 Host A 卡锁影响
    await act(async () => {
      await result.current.refreshAll();
    });
    expect(
      hostB.backend.requests.some(
        (r) =>
          r.method === 'POST' && r.path === '/v1/harnesses/agy/quota/refresh',
      ),
    ).toBe(true);
  });

  it('invalidates agyQuota when Go auth status transitions from null to true and stays non-error when disabled', async () => {
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);

    backend.agyAuthStatus = {
      authenticated: null,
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

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(() => useLiveProviderQuota({ api }), {
      wrapper,
    });

    await waitFor(() => {
      const agy = result.current.providers.find((p) => p.providerId === 'agy');
      expect(agy?.billingKind).toBe('unauthenticated');
    });

    const quotaFetchesBefore = backend.requests.filter(
      (r) => r.method === 'GET' && r.path === '/v1/harnesses/agy/quota',
    ).length;

    // 后端登录完成：authenticated 从 null 跳变为 true，必须自动失效并重拉 agyQuota
    backend.agyAuthStatus = {
      authenticated: true,
      auth_mode: 'personal_subscription',
      flow: null,
    };
    backend.agyQuota = {
      status: 'ok',
      fetched_at: backend.agyQuota.fetched_at,
      stale: false,
      error_message: null,
      most_constrained_percent: 18,
      buckets: [
        {
          id: 'gemini-weekly',
          group: 'Gemini models',
          label: 'Weekly',
          window: 'weekly',
          window_minutes: 10080,
          remaining_fraction: 0.82,
          used_percent: 18,
          resets_at: null,
        },
      ],
    };

    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: PROVIDER_QUOTA_QUERY_KEYS.agyAuth,
      });
    });

    await waitFor(() => {
      const quotaFetchesAfter = backend.requests.filter(
        (r) => r.method === 'GET' && r.path === '/v1/harnesses/agy/quota',
      ).length;
      expect(quotaFetchesAfter).toBeGreaterThan(quotaFetchesBefore);
      const agy = result.current.providers.find((p) => p.providerId === 'agy');
      expect(agy?.billingKind).toBe('windowed');
      expect(agy?.poolGroups?.[0]?.windows[0]?.usedPercent).toBe(18);
    });

    // 离线/禁用态下，即使 harnesses 已缓存且 agyQuota 未拉取，也绝不误报 AGY 读取失败
    const offlineClient = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    activeClients.push(offlineClient);
    offlineClient.setQueryData(PROVIDER_QUOTA_QUERY_KEYS.harnesses, {
      items: backend.harnesses,
    });

    const offlineWrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={offlineClient}>
        {children}
      </QueryClientProvider>
    );
    const { result: offlineResult } = renderHook(
      () => useLiveProviderQuota({ api, enabled: false }),
      { wrapper: offlineWrapper },
    );

    const offlineAgy = offlineResult.current.providers.find(
      (p) => p.providerId === 'agy',
    );
    expect(offlineAgy?.billingKind).toBe('windowed');
    expect(offlineAgy?.loading).toBe(false);
  });

  it('reactively subscribes to prefs.connection updates when api prop is omitted', async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    activeClients.push(queryClient);

    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation((input) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.href
              : input.url;
        if (url.includes('/v1/harnesses')) {
          return Promise.resolve(
            new Response(JSON.stringify({ items: [] }), {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            }),
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({
              window: '24h',
              window_start: '2026-12-22T00:00:00.000Z',
              window_end: '2026-12-23T00:00:00.000Z',
              harness: null,
              bot_id: null,
              input_tokens: 0,
              output_tokens: 0,
              cache_read_tokens: 0,
              cache_write_tokens: 0,
              total_tokens: 0,
              cost_usd_est: 0,
              cache_savings_usd_est: 0,
              run_count: 0,
              session_count: 0,
              active_days: 0,
              current_streak: 0,
              daily_series: [],
              heatmap_days: [],
              by_harness: [],
              by_bot: [],
              limits: [],
            }),
            {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            },
          ),
        );
      });

    window.sessionStorage.setItem('ello.token', 'reactive-web-token');

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(() => useLiveProviderQuota(), { wrapper });
    expect(fetchSpy).not.toHaveBeenCalled();

    act(() => {
      getPrefsActions().saveConnection({
        source: 'local',
        baseUrl: BASE_URL,
      });
    });

    await waitFor(() => {
      expect(fetchSpy.mock.calls.length).toBeGreaterThanOrEqual(2);
      expect(result.current.loading).toBe(false);
    });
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

  it('shows cold-start probing skeleton before initial harness probe resolves and refreshes 24h cost live when a Run finishes without switching sessions', async () => {
    const { backend, api, queryClient } = createLiveHarness();
    activeClients.push(queryClient);

    let resolveHarnesses!: (
      value: Awaited<ReturnType<ApiClient['listHarnesses']>>,
    ) => void;
    let currentClaudeCost = 0.92;

    const controlledApi: ProviderQuotaApiClient = {
      listHarnesses: vi.fn(
        () =>
          new Promise<Awaited<ReturnType<ApiClient['listHarnesses']>>>(
            (resolve) => {
              resolveHarnesses = resolve;
            },
          ),
      ),
      getAgyQuota: api.getAgyQuota,
      refreshAgyQuota: api.refreshAgyQuota,
      getAgyAuthStatus: api.getAgyAuthStatus,
      startAgyAuthLogin: api.startAgyAuthLogin,
      getUsage: vi.fn(
        async (
          query: Parameters<ApiClient['getUsage']>[0],
          signal?: AbortSignal,
        ) => {
          const base = await api.getUsage(query, signal);
          return {
            ...base,
            by_harness: base.by_harness.map((row) =>
              row.harness === 'claude'
                ? { ...row, cost_usd_est: currentClaudeCost }
                : row,
            ),
          };
        },
      ),
    };

    renderWithQueryClient(
      <LiveProviderQuota api={controlledApi} activeProviderId="claude" />,
      queryClient,
    );

    // 1. 冷启动首次探活尚未返回前：渲染中性脉冲骨架条，严禁闪现「未配置供应商」
    const probingTrigger = screen.getByTestId(
      'provider-quota-trigger-expanded',
    );
    expect(probingTrigger).toHaveAttribute('data-quota-provider', 'probing');
    expect(probingTrigger).toHaveTextContent('探测中');
    expect(probingTrigger.textContent).not.toContain('未配置供应商');

    // 2. 探活返回后显示初始 24h 费用 $0.92
    resolveHarnesses({ items: backend.harnesses });
    await waitFor(() => {
      expect(
        screen.getByTestId('provider-quota-trigger-expanded'),
      ).toHaveTextContent('$0.92');
    });

    // 3. 模拟 Run 计费完成（不切会话，SSE 触发 session 失效）：近 24h 费用即时刷新为 $1.42
    currentClaudeCost = 1.42;
    queryClient.setQueryData(['session', 'sess-live-1'], {
      id: 'sess-live-1',
      active_run: null,
    });
    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: ['session', 'sess-live-1'],
      });
    });

    await waitFor(() => {
      expect(
        screen.getByTestId('provider-quota-trigger-expanded'),
      ).toHaveTextContent('$1.42');
    });
  });
});
