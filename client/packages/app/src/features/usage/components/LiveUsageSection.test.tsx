import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { LiveUsageSection } from './LiveUsageSection';

import { ChromeLocaleContext } from '@/components/layouts/chrome';
import type { UsageReportWithModels, UsageWindow } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const CJK_RE = /[\u4e00-\u9fff]/;

interface RecordedUsageRequest {
  readonly path: string;
  readonly window: string | null;
  readonly botId: string | null;
  readonly harness: string | null;
  readonly signal?: AbortSignal | null;
}

type FetchInterceptor = (
  req: {
    readonly method: string;
    readonly url: URL;
    readonly signal?: AbortSignal | null;
  },
  next: () => Promise<Response>,
) => Promise<Response> | null;

function createDeferred<T = void>() {
  let resolve!: (value: T | PromiseLike<T>) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function makeLivePayload(
  overrides: Partial<UsageReportWithModels> & { readonly window: UsageWindow },
): UsageReportWithModels {
  const mult =
    overrides.window === '24h'
      ? 1
      : overrides.window === '7d'
        ? 4
        : overrides.window === '30d'
          ? 12
          : 30;
  return {
    window: overrides.window,
    window_start: '2026-11-24T00:00:00Z',
    window_end: '2026-12-23T23:59:59Z',
    bot_id: overrides.bot_id ?? null,
    harness: overrides.harness ?? null,
    session_count: overrides.session_count ?? 2 * mult,
    run_count: overrides.run_count ?? 10 * mult,
    input_tokens: overrides.input_tokens ?? 100_000 * mult,
    output_tokens: overrides.output_tokens ?? 50_000 * mult,
    cache_read_tokens: overrides.cache_read_tokens ?? 300_000 * mult,
    cache_write_tokens: overrides.cache_write_tokens ?? 50_000 * mult,
    total_tokens: overrides.total_tokens ?? 500_000 * mult,
    cost_usd_est: overrides.cost_usd_est ?? Number((1.25 * mult).toFixed(2)),
    cache_savings_usd_est:
      overrides.cache_savings_usd_est ?? Number((0.45 * mult).toFixed(2)),
    active_days: overrides.active_days ?? Math.min(mult, 28),
    current_streak: overrides.current_streak ?? 4,
    by_harness: overrides.by_harness ?? [
      {
        harness: 'claude',
        session_count: 2 * mult,
        run_count: 10 * mult,
        input_tokens: 100_000 * mult,
        output_tokens: 50_000 * mult,
        cache_read_tokens: 300_000 * mult,
        cache_write_tokens: 50_000 * mult,
        total_tokens: 500_000 * mult,
        cost_usd_est: Number((1.25 * mult).toFixed(2)),
        cache_savings_usd_est: Number((0.45 * mult).toFixed(2)),
        cost_share: 1,
        token_share: 1,
      },
    ],
    by_bot: overrides.by_bot ?? [
      {
        bot_id: SEED_BOT_IDS.devLead,
        bot_name: '@Dev Lead',
        session_count: 2 * mult,
        run_count: 10 * mult,
        input_tokens: 100_000 * mult,
        output_tokens: 50_000 * mult,
        cache_read_tokens: 300_000 * mult,
        cache_write_tokens: 50_000 * mult,
        total_tokens: 500_000 * mult,
        cost_usd_est: Number((1.25 * mult).toFixed(2)),
        cache_savings_usd_est: Number((0.45 * mult).toFixed(2)),
      },
    ],
    by_model: overrides.by_model ?? [
      {
        model: 'claude-sonnet-4-5',
        harness: 'claude',
        session_count: 2 * mult,
        run_count: 10 * mult,
        input_tokens: 100_000 * mult,
        output_tokens: 50_000,
        cached_tokens: 300_000 * mult,
        cache_read_tokens: 300_000 * mult,
        cache_write_tokens: 50_000 * mult,
        total_tokens: 500_000 * mult,
        cost_usd_est: Number((1.25 * mult).toFixed(2)),
        cache_savings_usd_est: Number((0.45 * mult).toFixed(2)),
      },
    ],
    daily_series: overrides.daily_series ?? [
      {
        date: '2026-12-22',
        session_count: mult,
        run_count: 5 * mult,
        input_tokens: 50_000 * mult,
        output_tokens: 25_000 * mult,
        cache_read_tokens: 150_000 * mult,
        cache_write_tokens: 25_000 * mult,
        total_tokens: 250_000 * mult,
        cost_usd_est: Number((0.6 * mult).toFixed(2)),
        cache_savings_usd_est: Number((0.2 * mult).toFixed(2)),
        cost_by_harness: { claude: Number((0.6 * mult).toFixed(2)) },
        tokens_by_harness: { claude: 250_000 * mult },
      },
      {
        date: '2026-12-23',
        session_count: mult,
        run_count: 5 * mult,
        input_tokens: 50_000 * mult,
        output_tokens: 25_000 * mult,
        cache_read_tokens: 150_000 * mult,
        cache_write_tokens: 25_000 * mult,
        total_tokens: 250_000 * mult,
        cost_usd_est: Number((0.65 * mult).toFixed(2)),
        cache_savings_usd_est: Number((0.25 * mult).toFixed(2)),
        cost_by_harness: { claude: Number((0.65 * mult).toFixed(2)) },
        tokens_by_harness: { claude: 250_000 * mult },
      },
    ],
    heatmap_days: overrides.heatmap_days ?? [
      {
        date: '2026-12-22',
        level: 2,
        session_count: mult,
        run_count: 5 * mult,
        total_tokens: 250_000 * mult,
        cost_usd_est: Number((0.6 * mult).toFixed(2)),
      },
      {
        date: '2026-12-23',
        level: 4,
        session_count: mult,
        run_count: 5 * mult,
        total_tokens: 250_000 * mult,
        cost_usd_est: Number((0.65 * mult).toFixed(2)),
      },
    ],
    limits: overrides.limits ?? [
      {
        id: 'global_runs',
        harness: null,
        label: 'Global concurrent runs',
        used: 1,
        limit: 6,
        unit: 'concurrent_runs',
        used_percent: 16.7,
        resets_at: null,
      },
      {
        id: 'harness_agy',
        harness: 'agy',
        label: 'agy concurrent runs',
        used: 0,
        limit: 4,
        unit: 'concurrent_runs',
        used_percent: 0,
        resets_at: null,
      },
    ],
  };
}

function createInstrumentedShell(
  backend: FakeBackend,
  interceptor?: FetchInterceptor,
) {
  const usageRequests: RecordedUsageRequest[] = [];
  const shell = createTestShell(backend);
  const originalFetch = shell.shellOptions.fetch;

  shell.shellOptions.fetch = async (input, init) => {
    const rawUrl =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const url = new URL(rawUrl);
    const method = (init?.method ?? 'GET').toUpperCase();
    const signal = init?.signal ?? null;

    if (method === 'GET' && url.pathname === '/v1/usage') {
      usageRequests.push({
        path: `${url.pathname}${url.search}`,
        window: url.searchParams.get('window'),
        botId: url.searchParams.get('bot_id'),
        harness: url.searchParams.get('harness'),
        signal,
      });
    }

    const invokeDefault = () => {
      if (!originalFetch) {
        throw new Error('Test shell fetch is unavailable');
      }
      return originalFetch(input, init);
    };

    if (interceptor) {
      const intercepted = interceptor({ method, url, signal }, invokeDefault);
      if (intercepted) return intercepted;
    }

    return invokeDefault();
  };

  return { shell, usageRequests };
}

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('LiveUsageSection (live GET /v1/usage wiring tests)', () => {
  let recordedErrors: unknown[][] = [];
  let restoreConsoleError: (() => void) | null = null;

  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
    recordedErrors = [];
    const spy = vi
      .spyOn(console, 'error')
      .mockImplementation((...args: unknown[]) => {
        recordedErrors.push(args);
      });
    restoreConsoleError = () => {
      spy.mockRestore();
    };
  });

  afterEach(() => {
    cleanup();
    resetOverlaysState();
    getPrefsActions().setLocale('zh-CN');
    restoreConsoleError?.();
    restoreConsoleError = null;
    const actErrors = recordedErrors.filter((args) =>
      args.some(
        (arg) =>
          typeof arg === 'string' &&
          (arg.includes('act(') || arg.includes('not wrapped in act')),
      ),
    );
    expect(actErrors).toEqual([]);
  });

  it('loads real GET /v1/usage + /v1/bots, switches time windows and filter combos, and resets empty filters', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const { shell, usageRequests } = createInstrumentedShell(backend);

    renderWithProviders(<LiveUsageSection />, { shell });

    // 首次加载默认查询 window=30d
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$42.60',
      );
    });
    expect(usageRequests[0]).toMatchObject({
      window: '30d',
      botId: null,
      harness: null,
    });

    // 切换时间窗口 30d -> 7d -> 24h
    await user.click(screen.getByTestId('usage-section-window-7d'));
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$9.94',
      );
    });
    expect(usageRequests.at(-1)).toMatchObject({
      window: '7d',
      botId: null,
      harness: null,
    });

    await user.click(screen.getByTestId('usage-section-window-24h'));
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$1.42',
      );
    });
    expect(usageRequests.at(-1)).toMatchObject({
      window: '24h',
      botId: null,
      harness: null,
    });

    // 组合筛选：按真实 Bot + 引擎（触发无匹配空态），然后点击「重置筛选」恢复 30d 全部
    const firstBot = backend.bots[0];
    expect(firstBot).toBeDefined();
    if (!firstBot) return;

    await user.click(screen.getByTestId('usage-section-bot-filter'));
    await user.click(
      await screen.findByRole('menuitem', { name: firstBot.name }),
    );
    await waitFor(() => {
      expect(usageRequests.at(-1)).toMatchObject({
        window: '24h',
        botId: firstBot.id,
        harness: null,
      });
    });

    await user.click(screen.getByTestId('usage-section-harness-filter'));
    await user.click(
      await screen.findByRole('menuitem', { name: 'Ello 内置' }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-empty')).toBeInTheDocument();
    });
    expect(usageRequests.at(-1)).toMatchObject({
      window: '24h',
      botId: firstBot.id,
      harness: 'native',
    });

    // 重置筛选 -> 回到 30d 全部并显示完整数据
    await user.click(screen.getByTestId('usage-section-reset-filters'));
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$42.60',
      );
    });
    expect(screen.getByTestId('usage-section-window-30d')).toHaveAttribute(
      'aria-pressed',
      'true',
    );
  });

  it('prevents stale out-of-order async responses from overwriting the latest window view', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const slow30d = createDeferred<Response>();
    let aborted30d = false;

    const { shell } = createInstrumentedShell(
      backend,
      ({ method, url, signal }) => {
        if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
        const win = url.searchParams.get('window');
        if (win === '30d') {
          signal?.addEventListener(
            'abort',
            () => {
              aborted30d = true;
            },
            { once: true },
          );
          return slow30d.promise;
        }
        if (win === '7d') {
          return Promise.resolve(
            jsonResponse(
              makeLivePayload({
                window: '7d',
                cost_usd_est: 7.77,
                total_tokens: 770_000,
                session_count: 7,
                run_count: 21,
              }),
            ),
          );
        }
        return null;
      },
    );

    renderWithProviders(<LiveUsageSection />, { shell });

    // 初始 30d 挂起 -> 显示骨架态
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-loading')).toBeInTheDocument();
    });

    // 快速切到 7d -> 立即取消 30d 并渲染 7d 最新结果
    await user.click(screen.getByTestId('usage-section-window-7d'));
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$7.77',
      );
    });
    expect(aborted30d).toBe(true);

    // 即使旧 30d Promise 延迟回包，也绝不能覆写当前 7d 视图
    slow30d.resolve(
      jsonResponse(
        makeLivePayload({
          window: '30d',
          cost_usd_est: 999.99,
          total_tokens: 99_000_000,
          session_count: 99,
          run_count: 999,
        }),
      ),
    );
    await Promise.resolve();
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$7.77',
      );
    });
    expect(screen.getByTestId('usage-section-subtitle')).toHaveTextContent(
      '最近 7 天',
    );
  });

  it('displays localized error state on 503 and recovers cleanly on Retry click', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    let attempt = 0;

    const { shell } = createInstrumentedShell(backend, ({ method, url }) => {
      if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
      attempt += 1;
      if (attempt === 1) {
        return Promise.resolve(
          jsonResponse(
            {
              type: 'urn:ello:error:common.service_unavailable',
              title: 'Service Unavailable',
              status: 503,
              code: 'common.service_unavailable',
              detail: 'SQLite usage ledger temporarily locked',
              origin: 'system',
              retryable: true,
            },
            503,
          ),
        );
      }
      return Promise.resolve(
        jsonResponse(
          makeLivePayload({
            window: '30d',
            cost_usd_est: 18.5,
            total_tokens: 1_850_000,
            session_count: 14,
            run_count: 52,
          }),
        ),
      );
    });

    renderWithProviders(<LiveUsageSection />, { shell });

    await waitFor(() => {
      expect(screen.getByTestId('usage-section-error')).toBeInTheDocument();
    });
    expect(screen.getByRole('alert')).toHaveTextContent(
      '服务正在停止或暂不可用',
    );

    await user.click(screen.getByTestId('usage-section-retry'));
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$18.50',
      );
    });
    expect(screen.queryByTestId('usage-section-error')).toBeNull();
    expect(attempt).toBe(2);
  });

  it('renders zero-usage empty state cleanly without false reset button when filters are default', async () => {
    const backend = new FakeBackend();
    const { shell } = createInstrumentedShell(backend, ({ method, url }) => {
      if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
      return Promise.resolve(
        jsonResponse(
          makeLivePayload({
            window: '30d',
            session_count: 0,
            run_count: 0,
            input_tokens: 0,
            output_tokens: 0,
            cache_read_tokens: 0,
            cache_write_tokens: 0,
            total_tokens: 0,
            cost_usd_est: 0,
            cache_savings_usd_est: 0,
            by_harness: [],
            by_bot: [],
            by_model: [],
            daily_series: [],
            heatmap_days: [],
          }),
        ),
      );
    });

    renderWithProviders(<LiveUsageSection />, { shell });

    await waitFor(() => {
      expect(screen.getByTestId('usage-section-empty')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('usage-section-reset-filters')).toBeNull();
    // 实时并发限额卡仍在空态下方展示
    expect(screen.getByTestId('usage-limits-card')).toBeInTheDocument();
  });

  it('retains historical bots from by_bot in filter options, renders zero leaked Chinese under English locale, and resets occlusion to 0', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    // 使用英文 Bot 名检验 en 模式下整棵 DOM 零中文
    for (const b of backend.bots) {
      b.name = `Bot ${b.id}`;
    }

    const { shell } = createInstrumentedShell(backend, ({ method, url }) => {
      if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
      return Promise.resolve(
        jsonResponse(
          makeLivePayload({
            window: '30d',
            by_bot: [
              {
                bot_id: 'bot-archived-9',
                bot_name: '@ArchivedAnalyst',
                session_count: 4,
                run_count: 16,
                input_tokens: 100_000,
                output_tokens: 50_000,
                cache_read_tokens: 200_000,
                cache_write_tokens: 50_000,
                total_tokens: 400_000,
                cost_usd_est: 3.25,
                cache_savings_usd_est: 0.9,
              },
            ],
          }),
        ),
      );
    });

    const rendered = renderWithProviders(
      <ChromeLocaleContext.Provider value="en">
        <LiveUsageSection />
      </ChromeLocaleContext.Provider>,
      { shell },
    );

    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$15.00',
      );
    });

    // en 模式下整棵 DOM（含 Go 后端 agy concurrent runs 限额卡）零漏中文
    expect(rendered.container.textContent).not.toMatch(CJK_RE);
    const limitsCard = screen.getByTestId('usage-limits-card');
    expect(within(limitsCard).getByText('Concurrency')).toBeInTheDocument();
    expect(
      within(limitsCard).queryByText(/concurrent_runs|agy concurrent/i),
    ).toBeNull();

    // 历史 Bot 出现在 Bot 筛选菜单中且零 @ 前缀，下拉开合与卸载均严格对称归零 nativeBrowserOccludedCount
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByTestId('usage-section-bot-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const archivedMenuItem = await screen.findByRole('menuitem', {
      name: 'ArchivedAnalyst',
    });
    expect(archivedMenuItem).toBeInTheDocument();
    await user.click(archivedMenuItem);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.getByTestId('usage-section-bot-filter')).toHaveTextContent(
      'ArchivedAnalyst',
    );

    // 引擎下拉打开时直接卸载组件，遮挡计数必须归零
    await user.click(screen.getByTestId('usage-section-harness-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    rendered.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('refreshes live report on manual Refresh click without replacing current data with skeleton', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    let callCount = 0;

    const { shell } = createInstrumentedShell(backend, ({ method, url }) => {
      if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
      callCount += 1;
      return Promise.resolve(
        jsonResponse(
          makeLivePayload({
            window: '30d',
            cost_usd_est: callCount === 1 ? 12.0 : 24.5,
            total_tokens: callCount === 1 ? 1_200_000 : 2_450_000,
          }),
        ),
      );
    });

    renderWithProviders(<LiveUsageSection />, { shell });

    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$12.00',
      );
    });

    await user.click(screen.getByTestId('usage-section-refresh'));
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$24.50',
      );
    });
    expect(callCount).toBe(2);
  });

  it('disables refresh during initial loading and guards rapid double-clicks without aborting in-flight refresh', async () => {
    const backend = new FakeBackend();
    const initialDeferred = createDeferred<Response>();
    const refreshDeferred = createDeferred<Response>();
    let usageCalls = 0;
    let refreshAborted = false;

    const { shell } = createInstrumentedShell(
      backend,
      ({ method, url, signal }) => {
        if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
        usageCalls += 1;
        if (usageCalls === 1) {
          return initialDeferred.promise;
        }
        if (usageCalls === 2) {
          signal?.addEventListener(
            'abort',
            () => {
              refreshAborted = true;
            },
            { once: true },
          );
          return refreshDeferred.promise;
        }
        return Promise.resolve(
          jsonResponse(
            makeLivePayload({
              window: '30d',
              cost_usd_est: 33.33,
              total_tokens: 3_330_000,
            }),
          ),
        );
      },
    );

    renderWithProviders(<LiveUsageSection />, { shell });

    // 首次加载骨架期间刷新按钮必须禁用
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-loading')).toBeInTheDocument();
    });
    const refreshBtn = screen.getByTestId('usage-section-refresh');
    expect(refreshBtn).toBeDisabled();
    expect(refreshBtn).toHaveAttribute('aria-busy', 'true');
    fireEvent.click(refreshBtn);
    expect(usageCalls).toBe(1);

    // 首次加载完成
    initialDeferred.resolve(
      jsonResponse(
        makeLivePayload({
          window: '30d',
          cost_usd_est: 10.0,
          total_tokens: 1_000_000,
        }),
      ),
    );
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$10.00',
      );
    });
    expect(refreshBtn).not.toBeDisabled();

    // 同 tick 连续触发两次点击（在 React 重渲染 disabled 前）：只允许派发 1 次刷新且不得中止在途请求
    fireEvent.click(refreshBtn);
    fireEvent.click(refreshBtn);
    expect(usageCalls).toBe(2);
    expect(refreshAborted).toBe(false);

    refreshDeferred.resolve(
      jsonResponse(
        makeLivePayload({
          window: '30d',
          cost_usd_est: 20.0,
          total_tokens: 2_000_000,
        }),
      ),
    );
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$20.00',
      );
    });
    expect(refreshAborted).toBe(false);

    // 刷新完成后允许再次手动刷新
    await waitFor(() => {
      expect(refreshBtn).not.toBeDisabled();
    });
    fireEvent.click(refreshBtn);
    await waitFor(() => {
      expect(screen.getByTestId('usage-section-kpi-cost')).toHaveTextContent(
        '$33.33',
      );
    });
    expect(usageCalls).toBe(3);
  });

  it('handles prototype-chain bot_id safely and strips malicious SVG/javascript avatar_ref in rendered DOM', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const svgPayload =
      'data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+PC9zdmc+';

    if (backend.bots[0]) {
      backend.bots[0].id = 'toString';
      backend.bots[0].name = 'ProtoSafeBot';
      backend.bots[0].avatar_ref = svgPayload;
    }
    if (backend.bots[1]) {
      backend.bots[1].id = 'constructor';
      backend.bots[1].name = 'JsAvatarBot';
      backend.bots[1].avatar_ref = 'javascript:alert(1)';
    }

    const { shell } = createInstrumentedShell(backend, ({ method, url }) => {
      if (method !== 'GET' || url.pathname !== '/v1/usage') return null;
      return Promise.resolve(
        jsonResponse(
          makeLivePayload({
            window: '30d',
            by_bot: [
              {
                bot_id: 'toString',
                bot_name: '@ProtoSafeBot',
                session_count: 3,
                run_count: 9,
                input_tokens: 100_000,
                output_tokens: 50_000,
                cache_read_tokens: 150_000,
                cache_write_tokens: 20_000,
                total_tokens: 320_000,
                cost_usd_est: 2.5,
                cache_savings_usd_est: 0.5,
              },
              {
                bot_id: 'constructor',
                bot_name: 'JsAvatarBot',
                session_count: 2,
                run_count: 6,
                input_tokens: 80_000,
                output_tokens: 40_000,
                cache_read_tokens: 100_000,
                cache_write_tokens: 10_000,
                total_tokens: 230_000,
                cost_usd_est: 1.5,
                cache_savings_usd_est: 0.3,
              },
              {
                bot_id: '__proto__',
                bot_name: 'ProtoKeyBot',
                session_count: 1,
                run_count: 3,
                input_tokens: 50_000,
                output_tokens: 20_000,
                cache_read_tokens: 30_000,
                cache_write_tokens: 5_000,
                total_tokens: 105_000,
                cost_usd_est: 0.8,
                cache_savings_usd_est: 0.1,
              },
            ],
          }),
        ),
      );
    });

    const { container } = renderWithProviders(<LiveUsageSection />, { shell });

    await waitFor(() => {
      expect(screen.getByTestId('usage-bot-row-toString')).toBeInTheDocument();
    });
    expect(screen.getByTestId('usage-bot-row-constructor')).toBeInTheDocument();
    expect(screen.getByTestId('usage-bot-row-__proto__')).toBeInTheDocument();

    // 打开 Bot 下拉菜单，确认卡片与浮层 DOM 均绝无 SVG DataURL 或 javascript: 图片载荷
    await user.click(screen.getByTestId('usage-section-bot-filter'));
    expect(
      await screen.findByRole('menuitem', { name: 'ProtoSafeBot' }),
    ).toBeInTheDocument();

    const imgs = [
      ...container.querySelectorAll('img'),
      ...document.body.querySelectorAll('img'),
    ];
    for (const img of imgs) {
      const src = img.getAttribute('src') ?? '';
      expect(src).not.toMatch(/^data:image\/svg\+xml/i);
      expect(src).not.toMatch(/^javascript:/i);
    }
  });
});
