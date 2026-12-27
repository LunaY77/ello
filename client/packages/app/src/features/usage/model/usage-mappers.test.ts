import { describe, expect, it } from 'vitest';

import {
  adaptUsageApiReport,
  buildBotAvatarMap,
  buildUsageQueryParams,
  createEmptyUsageSectionReport,
  filterUsageSectionReport,
  hasActiveUsageSectionFilters,
  isUsageSectionReportEmpty,
  lookupBotAvatar,
  mergeUsageBotOptions,
  normalizeUsageWindow,
  resolveBotFilterOptions,
  sanitizeUsageAvatarRef,
} from './usage-mappers';

import type { UsageReportWithModels } from '@/lib/api';

function buildApiPayload(): UsageReportWithModels {
  return {
    window: '30d',
    window_start: '2026-11-24T00:00:00Z',
    window_end: '2026-12-23T23:59:59Z',
    session_count: 12,
    run_count: 84,
    input_tokens: 400_000,
    output_tokens: 100_000,
    cache_read_tokens: 500_000,
    cache_write_tokens: 100_000,
    total_tokens: 1_100_000,
    cost_usd_est: 6.45,
    cache_savings_usd_est: 2.15,
    active_days: 19,
    current_streak: 5,
    by_harness: [
      {
        harness: 'claude',
        session_count: 8,
        run_count: 60,
        input_tokens: 300_000,
        output_tokens: 70_000,
        cache_read_tokens: 400_000,
        cache_write_tokens: 80_000,
        total_tokens: 850_000,
        cost_usd_est: 5.0,
        cache_savings_usd_est: 1.8,
        cost_share: 0.775,
        token_share: 0.773,
      },
      {
        harness: 'codex',
        session_count: 4,
        run_count: 24,
        input_tokens: 100_000,
        output_tokens: 30_000,
        cache_read_tokens: 100_000,
        cache_write_tokens: 20_000,
        total_tokens: 250_000,
        cost_usd_est: 1.45,
        cache_savings_usd_est: 0.35,
        cost_share: 0.225,
        token_share: 0.227,
      },
    ],
    by_bot: [
      {
        bot_id: 'bot-1',
        bot_name: '@主控',
        session_count: 7,
        run_count: 50,
        input_tokens: 250_000,
        output_tokens: 60_000,
        cache_read_tokens: 300_000,
        cache_write_tokens: 60_000,
        total_tokens: 670_000,
        cost_usd_est: 4.1,
        cache_savings_usd_est: 1.4,
      },
      {
        bot_id: 'bot-2',
        bot_name: '后端',
        session_count: 5,
        run_count: 34,
        input_tokens: 150_000,
        output_tokens: 40_000,
        cache_read_tokens: 200_000,
        cache_write_tokens: 40_000,
        total_tokens: 430_000,
        cost_usd_est: 2.35,
        cache_savings_usd_est: 0.75,
      },
    ],
    by_model: [
      {
        model: 'claude-sonnet-4-5',
        harness: 'claude',
        session_count: 8,
        run_count: 60,
        input_tokens: 300_000,
        output_tokens: 70_000,
        cached_tokens: 400_000,
        cache_read_tokens: 400_000,
        cache_write_tokens: 80_000,
        total_tokens: 850_000,
        cost_usd_est: 5.0,
        cache_savings_usd_est: 1.8,
      },
      {
        model: 'gpt-5.3-codex',
        harness: 'codex',
        session_count: 4,
        run_count: 24,
        input_tokens: 100_000,
        output_tokens: 30_000,
        cached_tokens: 100_000,
        cache_read_tokens: 100_000,
        cache_write_tokens: 20_000,
        total_tokens: 250_000,
        cost_usd_est: 1.45,
        cache_savings_usd_est: 0.35,
      },
    ],
    daily_series: [
      {
        date: '2026-12-22',
        session_count: 5,
        run_count: 30,
        input_tokens: 160_000,
        output_tokens: 40_000,
        cache_read_tokens: 200_000,
        cache_write_tokens: 40_000,
        total_tokens: 440_000,
        cost_usd_est: 2.45,
        cache_savings_usd_est: 0.85,
        cost_by_harness: { claude: 1.9, codex: 0.55 },
        tokens_by_harness: { claude: 340_000, codex: 100_000 },
      },
      {
        date: '2026-12-23',
        session_count: 7,
        run_count: 54,
        input_tokens: 240_000,
        output_tokens: 60_000,
        cache_read_tokens: 300_000,
        cache_write_tokens: 60_000,
        total_tokens: 660_000,
        cost_usd_est: 4.0,
        cache_savings_usd_est: 1.3,
        cost_by_harness: { claude: 3.1, codex: 0.9 },
        tokens_by_harness: { claude: 510_000, codex: 150_000 },
      },
    ],
    heatmap_days: [
      {
        date: '2026-12-22',
        level: 2,
        session_count: 5,
        run_count: 30,
        total_tokens: 440_000,
        cost_usd_est: 2.45,
      },
      {
        date: '2026-12-23',
        level: 4,
        session_count: 7,
        run_count: 54,
        total_tokens: 660_000,
        cost_usd_est: 4.0,
      },
    ],
    limits: [
      {
        id: 'global_runs',
        harness: null,
        label: 'Global concurrent runs',
        used: 2,
        limit: 6,
        unit: 'concurrent_runs',
        used_percent: 33.3,
        resets_at: null,
      },
      {
        id: 'harness_agy',
        harness: 'agy',
        label: 'agy concurrent runs',
        used: 1,
        limit: 4,
        unit: 'concurrent_runs',
        used_percent: 25,
        resets_at: null,
      },
    ],
  };
}

describe('usage-mappers (pure Node logic)', () => {
  it('builds canonical GET /v1/usage query params and strips all/blank values', () => {
    expect(
      buildUsageQueryParams({
        window: '30d',
        botFilter: 'all',
        harnessFilter: 'all',
      }),
    ).toEqual({ window: '30d' });

    expect(
      buildUsageQueryParams({
        window: '7d',
        botFilter: '  bot-1  ',
        harnessFilter: 'claude',
      }),
    ).toEqual({
      window: '7d',
      bot_id: 'bot-1',
      harness: 'claude',
    });

    expect(
      buildUsageQueryParams({
        window: '24h',
        botFilter: '   ',
        harnessFilter: 'all',
      }),
    ).toEqual({ window: '24h' });

    expect(normalizeUsageWindow('90d')).toBe('90d');
    expect(normalizeUsageWindow('all')).toBe('30d');
    expect(normalizeUsageWindow(undefined, '7d')).toBe('7d');
  });

  it('merges live bots, report by_bot rows, and retained historical bots with @ stripped and deduplicated', () => {
    const avatarMap = buildBotAvatarMap([
      { id: 'bot-1', avatar_ref: 'preset:lead' },
      { id: 'bot-2', avatar_ref: null },
      { id: '   ', avatar_ref: 'preset:ignored' },
    ]);
    expect(avatarMap).toBeInstanceOf(Map);
    expect(avatarMap.get('bot-1')).toBe('preset:lead');
    expect(avatarMap.get('bot-2')).toBeNull();
    expect(avatarMap.size).toBe(2);

    const merged = mergeUsageBotOptions(
      [
        { id: 'bot-1', name: '@主控', avatar_ref: 'preset:lead' },
        { id: 'bot-2', name: '后端', avatar_ref: 'preset:backend' },
      ],
      [
        {
          botId: 'bot-1',
          botName: '@旧名主控',
          avatar: null,
          sessions: 1,
          runs: 1,
          costUsd: 1,
          cacheSavingsUsd: 0,
          inputTokens: 100,
          outputTokens: 50,
          cacheReadTokens: 0,
          cacheWriteTokens: 0,
          totalTokens: 150,
        },
        {
          botId: 'bot-archived',
          botName: '@历史归档Bot',
          avatar: null,
          sessions: 2,
          runs: 4,
          costUsd: 0.5,
          cacheSavingsUsd: 0.1,
          inputTokens: 50,
          outputTokens: 20,
          cacheReadTokens: 10,
          cacheWriteTokens: 0,
          totalTokens: 80,
        },
      ],
      [
        { id: 'bot-2', name: '重复后端', avatar: null },
        { id: 'bot-retained', name: '@已选历史Bot', avatar: 'preset:studio' },
      ],
    );

    expect(merged).toEqual([
      { id: 'bot-1', name: '主控', avatar: 'preset:lead' },
      { id: 'bot-2', name: '后端', avatar: 'preset:backend' },
      { id: 'bot-archived', name: '历史归档Bot', avatar: null },
      { id: 'bot-retained', name: '已选历史Bot', avatar: 'preset:studio' },
    ]);

    const deduped = resolveBotFilterOptions(
      [
        { id: 'b1', name: '@主控', avatar: 'preset:lead' },
        { id: 'b1', name: '@重复主控', avatar: 'preset:lead' },
        { id: 'b2', name: '后端', avatar: 'preset:backend' },
      ],
      [],
    );
    expect(deduped).toEqual([
      { id: 'b1', name: '主控', avatar: 'preset:lead' },
      { id: 'b2', name: '后端', avatar: 'preset:backend' },
    ]);
  });

  it('adapts real GET /v1/usage payload losslessly with run_count, by_model, by_bot avatars, and limits', () => {
    const apiPayload = buildApiPayload();
    const adapted = adaptUsageApiReport(apiPayload, {
      botAvatars: { 'bot-1': 'preset:lead', 'bot-2': 'preset:backend' },
    });

    expect(adapted.window).toBe('30d');
    expect(adapted.totalSessions).toBe(12);
    expect(adapted.totalRuns).toBe(84);
    expect(adapted.netSpendUsd).toBe(6.45);
    expect(adapted.cacheSavingsUsd).toBe(2.15);
    expect(adapted.tokens).toEqual({
      input: 400_000,
      output: 100_000,
      cacheRead: 500_000,
      cacheWrite: 100_000,
      total: 1_100_000,
    });
    expect(adapted.byBot[0]?.botName).toBe('主控');
    expect(adapted.byBot[0]?.avatar).toBe('preset:lead');
    expect(adapted.byBot[1]?.avatar).toBe('preset:backend');
    expect(adapted.byModel).toHaveLength(2);
    expect(adapted.byModel[0]?.model).toBe('claude-sonnet-4-5');
    expect(adapted.daily).toHaveLength(2);
    expect(adapted.activity.cells).toHaveLength(2);
    expect(adapted.activity.activeDays).toBe(19);
    expect(adapted.activity.currentStreak).toBe(5);
    expect(adapted.limits).toHaveLength(2);
    expect(adapted.limits[0]?.usedPercent).toBe(33);
    expect(adapted.limits[1]?.harness).toBe('agy');
    expect(isUsageSectionReportEmpty(adapted)).toBe(false);
  });

  it('handles missing optional by_model and falls back to cached_tokens when cache_read_tokens is omitted', () => {
    const payload = buildApiPayload();
    delete payload.by_model;
    const withoutModels = adaptUsageApiReport(payload);
    expect(withoutModels.byModel).toEqual([]);

    const rawFallbackPayload = JSON.parse(
      JSON.stringify({
        ...buildApiPayload(),
        by_model: [
          {
            model: '  kimi-k3  ',
            harness: 'native',
            input_tokens: 1000,
            output_tokens: 500,
            cached_tokens: 2500,
            cache_write_tokens: 100,
            cost_usd_est: 0.123,
          },
        ],
      }),
    ) as UsageReportWithModels;
    const withCachedFallback = adaptUsageApiReport(rawFallbackPayload);
    expect(withCachedFallback.byModel).toHaveLength(1);
    expect(withCachedFallback.byModel[0]?.model).toBe('kimi-k3');
    expect(withCachedFallback.byModel[0]?.cacheReadTokens).toBe(2500);
    expect(withCachedFallback.byModel[0]?.totalTokens).toBe(4100);
    expect(withCachedFallback.byModel[0]?.costUsd).toBe(0.12);
  });

  it('filters reports deterministically across harness, bot, and non-matching combinations', () => {
    const adapted = adaptUsageApiReport(buildApiPayload(), {
      botAvatars: { 'bot-1': 'preset:lead' },
    });

    const codexOnly = filterUsageSectionReport(adapted, {
      harnessFilter: 'codex',
    });
    expect(codexOnly.providers).toHaveLength(1);
    expect(codexOnly.providers[0]?.harness).toBe('codex');
    expect(codexOnly.providers[0]?.costShare).toBeCloseTo(1, 5);
    expect(codexOnly.netSpendUsd).toBe(1.45);
    expect(codexOnly.totalSessions).toBe(4);
    expect(codexOnly.totalRuns).toBe(24);
    expect(codexOnly.byModel.map((m) => m.model)).toEqual(['gpt-5.3-codex']);

    const noMatch = filterUsageSectionReport(adapted, {
      harnessFilter: 'native',
    });
    expect(isUsageSectionReportEmpty(noMatch)).toBe(true);
    expect(noMatch.limits).toHaveLength(1);

    const bot1Only = filterUsageSectionReport(adapted, {
      botFilter: 'bot-1',
    });
    expect(bot1Only.byBot).toHaveLength(1);
    expect(bot1Only.byBot[0]?.botId).toBe('bot-1');
    expect(bot1Only.netSpendUsd).toBe(4.1);
    expect(bot1Only.totalSessions).toBe(7);
    expect(bot1Only.totalRuns).toBe(50);
    expect(bot1Only.tokens.total).toBe(670_000);

    expect(
      hasActiveUsageSectionFilters({
        window: '30d',
        botFilter: 'all',
        harnessFilter: 'all',
      }),
    ).toBe(false);
    expect(
      hasActiveUsageSectionFilters({
        window: '7d',
        botFilter: 'all',
        harnessFilter: 'all',
      }),
    ).toBe(true);
    expect(isUsageSectionReportEmpty(createEmptyUsageSectionReport())).toBe(
      true,
    );
  });

  it('guards prototype-chain keys (__proto__/toString/constructor) and trims bot_id consistently', () => {
    const avatarMap = buildBotAvatarMap([
      { id: '__proto__', avatar_ref: 'preset:lead' },
      { id: '  bot-trim  ', avatar_ref: 'preset:fox' },
      { id: 'toString', avatar_ref: 'preset:owl' },
    ]);

    expect(avatarMap.get('__proto__')).toBe('preset:lead');
    expect(avatarMap.get('bot-trim')).toBe('preset:fox');
    expect(avatarMap.get('toString')).toBe('preset:owl');

    // 普通空对象查找原型链属性必须安全返回 null，绝不泄露 Object.prototype 方法
    const plainAvatars: Record<string, string> = {
      'bot-trim': 'preset:fox',
    };
    expect(lookupBotAvatar(plainAvatars, 'toString')).toBeNull();
    expect(lookupBotAvatar(plainAvatars, 'constructor')).toBeNull();
    expect(lookupBotAvatar(plainAvatars, 'valueOf')).toBeNull();
    expect(lookupBotAvatar(plainAvatars, '__proto__')).toBeNull();
    expect(lookupBotAvatar(plainAvatars, '  bot-trim  ')).toBe('preset:fox');

    const payload: UsageReportWithModels = {
      ...buildApiPayload(),
      by_bot: [
        {
          bot_id: 'toString',
          bot_name: 'ToStringBot',
          session_count: 1,
          run_count: 2,
          input_tokens: 100,
          output_tokens: 50,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 150,
          cost_usd_est: 0.1,
          cache_savings_usd_est: 0,
        },
        {
          bot_id: 'constructor',
          bot_name: 'ConstructorBot',
          session_count: 1,
          run_count: 2,
          input_tokens: 100,
          output_tokens: 50,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 150,
          cost_usd_est: 0.1,
          cache_savings_usd_est: 0,
        },
        {
          bot_id: '  bot-trim  ',
          bot_name: 'TrimmedBot',
          session_count: 1,
          run_count: 2,
          input_tokens: 100,
          output_tokens: 50,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 150,
          cost_usd_est: 0.1,
          cache_savings_usd_est: 0,
        },
      ],
    };

    const adaptedFromPlain = adaptUsageApiReport(payload, {
      botAvatars: plainAvatars,
    });
    expect(adaptedFromPlain.byBot[0]?.avatar).toBeNull();
    expect(adaptedFromPlain.byBot[1]?.avatar).toBeNull();
    expect(adaptedFromPlain.byBot[2]?.botId).toBe('bot-trim');
    expect(adaptedFromPlain.byBot[2]?.avatar).toBe('preset:fox');

    const adaptedFromMap = adaptUsageApiReport(payload, {
      botAvatars: avatarMap,
    });
    expect(adaptedFromMap.byBot[0]?.avatar).toBe('preset:owl');
    expect(adaptedFromMap.byBot[1]?.avatar).toBeNull();
    expect(adaptedFromMap.byBot[2]?.avatar).toBe('preset:fox');
  });

  it('sanitizes avatar_ref across all mappers and blocks SVG DataURL, javascript:, public HTTP, userinfo, and control chars', () => {
    const svgPayload =
      'data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+PC9zdmc+';
    expect(sanitizeUsageAvatarRef(svgPayload)).toBeNull();
    expect(sanitizeUsageAvatarRef('javascript:alert(1)')).toBeNull();
    expect(sanitizeUsageAvatarRef('http://evil.example.com/a.png')).toBeNull();
    expect(
      sanitizeUsageAvatarRef('https://user:pass@cdn.example.com/a.png'),
    ).toBeNull();
    expect(sanitizeUsageAvatarRef('/../secret/avatar.png')).toBeNull();
    expect(sanitizeUsageAvatarRef('https:///@evil.com/a.png')).toBeNull();
    expect(sanitizeUsageAvatarRef('http:///localhost/a.png')).toBeNull();
    expect(sanitizeUsageAvatarRef('https://@cdn.example.com/a.png')).toBeNull();
    expect(
      sanitizeUsageAvatarRef('https://example.com/a.png);background:red'),
    ).toBeNull();
    expect(sanitizeUsageAvatarRef('preset:lead\n')).toBeNull();
    expect(
      sanitizeUsageAvatarRef('https://cdn.example.com/a\r\nb.png'),
    ).toBeNull();
    expect(sanitizeUsageAvatarRef(12345)).toBeNull();

    // 放行受控预设、安全位图 DataURL、HTTPS、回环 HTTP 与安全站内相对位图路径
    expect(sanitizeUsageAvatarRef('preset:lead')).toBe('preset:lead');
    expect(sanitizeUsageAvatarRef('PRESET:LEAD')).toBe('preset:lead');
    expect(sanitizeUsageAvatarRef('data:image/png;base64,iVBORw0KGgo=')).toBe(
      'data:image/png;base64,iVBORw0KGgo=',
    );
    expect(sanitizeUsageAvatarRef('https://cdn.example.com/bot.webp')).toBe(
      'https://cdn.example.com/bot.webp',
    );
    expect(sanitizeUsageAvatarRef('http://127.0.0.1:8765/bot.png')).toBe(
      'http://127.0.0.1:8765/bot.png',
    );
    expect(sanitizeUsageAvatarRef('/assets/avatar.png')).toBe(
      '/assets/avatar.png',
    );

    const safeMap = buildBotAvatarMap([
      { id: 'bot-svg', avatar_ref: svgPayload },
      { id: 'bot-js', avatar_ref: 'javascript:alert(1)' },
      { id: 'bot-ok', avatar_ref: 'preset:fox' },
    ]);
    expect(safeMap.get('bot-svg')).toBeNull();
    expect(safeMap.get('bot-js')).toBeNull();
    expect(safeMap.get('bot-ok')).toBe('preset:fox');

    const merged = mergeUsageBotOptions(
      [{ id: 'bot-svg', name: 'SvgBot', avatar_ref: svgPayload }],
      [],
      [{ id: 'bot-js', name: 'JsBot', avatar: 'javascript:alert(1)' }],
    );
    expect(merged).toEqual([
      { id: 'bot-svg', name: 'SvgBot', avatar: null },
      { id: 'bot-js', name: 'JsBot', avatar: null },
    ]);

    const resolved = resolveBotFilterOptions(
      [{ id: 'bot-svg', name: 'SvgBot', avatar: svgPayload }],
      [],
    );
    expect(resolved[0]?.avatar).toBeNull();
  });
});
