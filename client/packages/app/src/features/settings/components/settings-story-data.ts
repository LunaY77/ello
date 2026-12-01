import type {
  ConnectionSessionOptions,
  Credentials,
} from '@/features/connection';
import type { Agent, Health, ModelSource } from '@/lib/api';
import type { NotificationPermission, NotificationSink } from '@/lib/notify';
import type { ConnectionView } from '@/store/shell';

export const IDLE_CREDENTIALS: Credentials = {
  localAvailable: true,
  load: () => new Promise(() => undefined),
  save: () => Promise.resolve(),
  clear: () => Promise.resolve(),
};

export const IDLE_SHELL_OPTIONS: ConnectionSessionOptions = {
  fetch: () => new Promise(() => undefined),
  sleep: () => new Promise(() => undefined),
  wait: 25,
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

export const SAMPLE_AGENTS: Record<string, Agent> = {
  ello: {
    name: 'ello',
    description: '默认主助手 Agent，负责与你对话并协调任务分派。',
    harness: 'native',
    boundary: 'workspace',
    grants: [],
    model: 'primary',
    resolved_model: 'gpt-5.4',
    tools: ['read', 'grep', 'glob', 'bash', 'memory_read', 'memory_write'],
    delegable: false,
    origin: 'builtin',
    path: 'builtin://ello',
  },
  'claude-coder': {
    name: 'claude-coder',
    description: '调用本机 Claude Code 执行复杂代码修改与测试。',
    harness: 'claude-code',
    boundary: 'workspace',
    grants: [],
    model: null,
    resolved_model: null,
    tools: null,
    delegable: true,
    origin: 'builtin',
    path: 'builtin://claude-coder',
  },
  reviewer: {
    name: 'reviewer',
    description: '只读审查代码改动、类型安全与无障碍规范。',
    harness: 'native',
    boundary: 'full',
    grants: [],
    model: 'fast',
    resolved_model: 'gpt-5.4-mini',
    tools: [
      'read',
      'glob',
      'grep',
      'bash',
      'skill',
      'memory_read',
      'edit',
      'write',
    ],
    delegable: true,
    origin: 'user',
    path: '/Users/owner/.ello/agents/reviewer.md',
  },
};

export const OVERFLOW_AGENTS: Record<string, Agent> = {
  ...SAMPLE_AGENTS,
  ...Object.fromEntries(
    Array.from({ length: 5 }, (_, index) => {
      const name = `custom-specialist-agent-${index + 1}`;
      return [
        name,
        {
          name,
          description: `第 ${index + 1} 个自定义领域 Agent：负责跨仓库分析、文档校验与长链路自动化任务执行，用于验证多卡片滚动与长路径折行。`,
          harness: 'native',
          boundary: 'workspace',
          grants: [
            '/Users/owner/Documents/Code/ello/repos/ello-refactor',
            '/Users/owner/Documents/Shared/knowledge-base-archive',
            '~/Downloads/exports',
          ],
          model: 'reasoning-high',
          resolved_model: 'claude-sonnet-4-6-20260217-extended',
          tools: Array.from(
            { length: 14 },
            (__, t) => `tool_capability_${t + 1}`,
          ),
          delegable: true,
          origin: 'user' as const,
          path: `/Users/owner/.ello/agents/nested/team/very-long-agent-definition-name-${index + 1}.md`,
        } satisfies Agent,
      ];
    }),
  ),
};

export const SAMPLE_MODEL_SOURCE: ModelSource = {
  source: 'file',
  path: '/Users/owner/.ello/models.json',
  ok: true,
  error: null,
  primary: 'gpt-5.4',
  auxiliary: 'gpt-5.4-mini',
  models: [
    {
      id: 'gpt-5.4',
      name: 'GPT-5.4',
      context: 256_000,
      output: 32_768,
      images: true,
      efforts: ['low', 'medium', 'high'],
    },
    {
      id: 'gpt-5.4-mini',
      name: 'GPT-5.4 Mini',
      context: 128_000,
      output: 16_384,
      images: true,
      efforts: ['low', 'medium'],
    },
    {
      id: 'claude-sonnet-4-6',
      name: 'Claude Sonnet 4.6',
      context: 200_000,
      output: 16_384,
      images: false,
      efforts: [],
    },
  ],
};

export const EMPTY_MODEL_SOURCE: ModelSource = {
  source: 'config',
  path: '/Users/owner/.ello/config.toml',
  ok: true,
  error: null,
  primary: null,
  auxiliary: null,
  models: [],
};

export const BROKEN_MODEL_SOURCE: ModelSource = {
  source: 'file',
  path: '/Users/owner/.ello/models.json',
  ok: false,
  error: 'invalid_json: unexpected token at line 12',
  primary: null,
  auxiliary: null,
  models: [],
};

export const OVERFLOW_MODEL_SOURCE: ModelSource = {
  source: 'file',
  path: '/Users/owner/.ello/configurations/production/multi-provider-models-registry.json',
  ok: true,
  error: null,
  primary: 'provider/very-long-primary-model-identifier-v2-2026',
  auxiliary: 'provider/very-long-auxiliary-model-identifier-fast',
  models: Array.from({ length: 12 }, (_, index) => ({
    id: `upstream/custom-model-identifier-with-long-suffix-${index + 1}`,
    name: `自定义模型 ${index + 1}（超长名称用于验证换行与对齐）`,
    context: 1_000_000,
    output: 65_536,
    images: index % 2 === 0,
    efforts: ['minimal', 'low', 'medium', 'high', 'xhigh'],
  })),
};

export const HEALTHY_HEALTH: Health = {
  status: 'ok',
  version: '0.4.2',
  started_at: '2026-11-26T02:00:00Z',
  timezone: 'Asia/Shanghai',
  model_source: {
    source: 'file',
    ok: true,
    error: null,
    primary: 'gpt-5.4',
  },
  connectors: {
    feishu: { enabled: true, connected: true, error: null },
    qq: { enabled: true, connected: true, error: null },
  },
  counts: {
    running_runs: 1,
    pending_events: 2,
    outbox_pending: 0,
    outbox_dead: 0,
    outbox_uncertain: 0,
    approvals_pending: 0,
  },
  quiet_hours: { active: false, until: null },
};

export const DEGRADED_HEALTH: Health = {
  status: 'degraded',
  version: '0.4.2-rc1',
  started_at: '2026-11-25T10:00:00Z',
  timezone: 'Asia/Shanghai',
  model_source: {
    source: 'file',
    ok: false,
    error: 'missing_api_key',
    primary: null,
  },
  connectors: {
    feishu: {
      enabled: true,
      connected: false,
      error: 'WebSocket handshake timed out (408)',
    },
    qq: {
      enabled: false,
      connected: false,
      error: null,
    },
  },
  counts: {
    running_runs: 3,
    pending_events: 14,
    outbox_pending: 2,
    outbox_dead: 4,
    outbox_uncertain: 1,
    approvals_pending: 2,
  },
  quiet_hours: { active: true, until: '2026-11-26T23:00:00Z' },
};

export const OVERFLOW_HEALTH: Health = {
  ...DEGRADED_HEALTH,
  version: '0.4.2-nightly+20261126.abcdef123456',
  timezone: 'America/Argentina/Buenos_Aires',
  connectors: {
    feishu: {
      enabled: true,
      connected: false,
      error:
        'Upstream gateway returned HTTP 502 Bad Gateway while refreshing tenant_access_token after 5 retries',
    },
    qq: {
      enabled: true,
      connected: false,
      error: 'reconnecting',
    },
  },
  counts: {
    running_runs: 128,
    pending_events: 4096,
    outbox_pending: 312,
    outbox_dead: 99,
    outbox_uncertain: 47,
    approvals_pending: 25,
  },
};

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
