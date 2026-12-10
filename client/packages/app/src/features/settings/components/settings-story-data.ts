import type {
  ConnectionSessionOptions,
  Credentials,
} from '@/features/connection';
import type { Bot, HarnessInfo, Health, Project, Worktree } from '@/lib/api';
import type { NotificationPermission, NotificationSink } from '@/lib/notify';
import type { ConnectionView } from '@/store/connection';
import {
  createDefaultBots,
  createDefaultHarnesses,
  createDefaultProjects,
  createDefaultWorktrees,
} from '@/testing/fake-seed';

export const IDLE_CREDENTIALS: Credentials = {
  localAvailable: true,
  load: () => new Promise(() => undefined),
  save: () => Promise.resolve(),
  clear: () => Promise.resolve(),
};

export const IDLE_SHELL_OPTIONS: ConnectionSessionOptions = {
  fetch: () => new Promise(() => undefined),
  sleep: () => new Promise(() => undefined),
  healthInterval: 0,
};

export function createNotificationSink(
  initial: NotificationPermission,
  next: NotificationPermission = 'granted',
): NotificationSink {
  let current = initial;
  return {
    permission: () => Promise.resolve(current),
    request: () => {
      current = next;
      return Promise.resolve(current);
    },
    show: () => Promise.resolve(),
  };
}

const STAMP = '2026-12-02T08:00:00.000Z';
const DEFAULT_BOTS = createDefaultBots(STAMP);

export const SAMPLE_AGENTS: Record<string, Bot> = Object.fromEntries(
  DEFAULT_BOTS.map((bot) => [bot.handle, bot]),
);

export const OVERFLOW_AGENTS: Record<string, Bot> = {
  ...SAMPLE_AGENTS,
  ...Object.fromEntries(
    Array.from({ length: 5 }, (_, index) => {
      const handle = `custom-specialist-${index + 1}`;
      const base = DEFAULT_BOTS[0];
      if (!base) throw new Error('Missing base seeded bot');
      return [
        handle,
        {
          ...base,
          id: `01JBOTOVERFLOWSTORY000000${index + 1}`,
          handle,
          display_name: `Custom Specialist ${index + 1}`,
          role: `第 ${index + 1} 个自定义领域 Bot：负责跨仓库分析、文档校验与长链路自动化任务执行，用于验证多卡片滚动与长路径折行。`,
        } satisfies Bot,
      ];
    }),
  ),
};

export const SAMPLE_MODEL_SOURCE: HarnessInfo[] = createDefaultHarnesses(STAMP);

export const EMPTY_MODEL_SOURCE: HarnessInfo[] = [];

export const BROKEN_MODEL_SOURCE: HarnessInfo[] = createDefaultHarnesses(
  STAMP,
).map((h) => {
  if (h.harness_id === 'native') {
    return { ...h, installed: true, healthy: true, models: [] };
  }
  if (h.harness_id === 'claude') {
    return { ...h, installed: true, healthy: false, models: [] };
  }
  return {
    ...h,
    healthy: false,
    installed: false,
    models: [],
  };
});

export const OVERFLOW_MODEL_SOURCE: HarnessInfo[] = createDefaultHarnesses(
  STAMP,
).map((h, idx) =>
  idx === 0
    ? {
        ...h,
        models: Array.from({ length: 12 }, (_, mIdx) => ({
          model_id: `upstream/custom-model-identifier-with-long-suffix-${mIdx + 1}`,
          display_name: `自定义模型 ${mIdx + 1}（超长名称用于验证换行与对齐）`,
          available: true,
          context_window: 1_000_000,
          effort_levels: ['minimal', 'low', 'medium', 'high', 'xhigh'],
          fast: true,
          ultracode: false,
          supports_vision: mIdx % 2 === 0,
          provider_commands: [],
        })),
      }
    : h,
);

const BASE_OBS = {
  enabled: false,
  exporter: 'none' as const,
  content_policy: 'metadata' as const,
  langfuse_configured: false,
  langfuse_base_url: null,
  exported_spans: 0,
  failed_exports: 0,
  trace_url_template: null,
};

export const HEALTHY_HEALTH: Health = {
  status: 'ok',
  version: '2.0.0',
  api_schema_version: 2,
  db_ok: true,
  draining: false,
  active_runs: 1,
  connectors_connected: 2,
  desktop_host_online: false,
  server_time: '2026-12-02T08:00:00Z',
  observability: BASE_OBS,
};

export const DEGRADED_HEALTH: Health = {
  status: 'degraded',
  version: '2.0.0-rc1',
  api_schema_version: 2,
  db_ok: false,
  draining: false,
  active_runs: 3,
  connectors_connected: 0,
  desktop_host_online: false,
  server_time: '2026-12-02T08:00:00Z',
  observability: {
    ...BASE_OBS,
    enabled: true,
    exporter: 'langfuse',
    failed_exports: 4,
  },
};

export const OVERFLOW_HEALTH: Health = {
  ...DEGRADED_HEALTH,
  version: '2.0.0-nightly+20261202.abcdef123456',
  active_runs: 128,
  connectors_connected: 12,
};

export const SAMPLE_PROJECTS: Project[] = createDefaultProjects(STAMP);

export const SAMPLE_WORKTREES: Worktree[] = createDefaultWorktrees(STAMP);

export const OVERFLOW_PROJECTS: Project[] = [
  ...SAMPLE_PROJECTS,
  ...Array.from({ length: 22 }, (_, index) => {
    const n = index + 1;
    return {
      id: `01JPROJOVERFLOWSTORY0000${String(n).padStart(2, '0')}`,
      name: `workspace-service-${n}-with-a-very-long-repository-title`,
      root_path: `/Users/developer/code/enterprise-monorepo/services/tier-${(n % 3) + 1}/workspace-service-${n}`,
      host_id: 'local',
      is_git_repo: true,
      git_provider: 'github' as const,
      default_bot_id: DEFAULT_BOTS[0]?.id ?? null,
      default_branch: n % 2 === 0 ? 'main' : 'release/v2.4-long-branch-name',
      nested_repos: n % 3 === 0 ? ['packages/core', 'packages/ui'] : [],
      archived_at: null,
      revision: 1,
      created_at: STAMP,
      updated_at: STAMP,
    } satisfies Project;
  }),
];

export function connectionOf(
  overrides: Partial<ConnectionView> = {},
): ConnectionView {
  return {
    phase: 'live',
    reason: null,
    error: null,
    attempt: 0,
    retryIn: null,
    nextRetryAt: null,
    everLive: true,
    health: HEALTHY_HEALTH,
    ...overrides,
  };
}
