/**
 * 控制面 OpenAPI 契约测试种子数据：
 * - 所有 Bot/Project/Worktree/Session 均使用不可变 ID（UI 展示 `@${bot.handle}`）
 * - 零 `LocalizedText`（全部实体字段为纯 `string`）
 * - 严格匹配 `docs/openapi.json`（只用 `import type`，Node 可直接剥离类型执行）
 */
import type {
  AppSettings,
  Automation,
  Bot,
  CodeComment,
  Connector,
  DiffFileEntry,
  FileContentResponse,
  HarnessInfo,
  InboxItem,
  MemoryTopicDetail,
  PrItem,
  Project,
  Session,
  SkillDescriptor,
  TreeNode,
  UsageReport,
  UsageWindow,
  WhitelistMember,
  Worktree,
} from '../lib/api/types';

export const SEED_BOT_IDS = {
  devLead: '01JBOT0000000000000DEVLEAD',
  dailyBrief: '01JBOT0000000000DAILYBRIEF',
  researcher: '01JBOT0000000000RESEARCHER',
  qaWatch: '01JBOT0000000000000QAWATCH',
} as const;

export const SEED_PROJECT_IDS = {
  ello: '01JPRJ0000000000000000ELLO',
  elloWeb: '01JPRJ0000000000000ELLOWEB',
} as const;

export const SEED_WORKTREE_IDS = {
  elloMain: '01JWT0000000000000ELLOMAIN',
  elloConnectors: '01JWT000000000000000000WT5',
  elloBench: '01JWT0000000000000000BENCH',
  elloWebMain: '01JWT00000000000ELLOWEBMAN',
} as const;

export const SEED_CONNECTOR_IDS = {
  qq: '01JCON000000000000000000QQ',
  feishu: '01JCON00000000000000FEISHU',
} as const;

export interface SeedFileEntry {
  path: string;
  language: string;
  content: string;
  etag: string;
}

export function createDefaultSettings(): AppSettings {
  return {
    continue_threads_after_restart: false,
    default_delivery_mode: 'steer',
    default_permission_mode: 'accept_edits',
    fallback_model: 'Claude Sonnet 5.5',
    ghost_suggestions_enabled: true,
    keep_awake: false,
    max_background_runs: 2,
    max_global_runs: 6,
    max_runs_per_bot: 3,
    noise_reduction_mode: 'off',
    quit_hold: false,
    revision: 1,
    strip_agent_coauthors: true,
    suppress_notifications_while_focused: true,
    updated_at: null,
  };
}

export function createDefaultHarnesses(stamp: string): HarnessInfo[] {
  return [
    {
      harness_id: 'claude',
      installed: true,
      healthy: true,
      auth_mode: 'personal_subscription',
      cli_version: '2.1.12',
      latest_version: '2.1.12',
      upgrade_available: false,
      upgrade_hint: null,
      probed_at: stamp,
      skill_roots: ['~/.claude/skills', '.claude/skills'],
      capabilities: {
        exact_context_breakdown: true,
        inline_tool_approval: true,
        live_steer: true,
        mid_run_model_switch: true,
        native_compact: true,
        native_fork_any_node: true,
        native_fork_at_head: true,
        native_rewind_any_node: true,
        prompt_suggestions: true,
        streaming_reasoning: true,
        streaming_text: true,
        streaming_tool_events: true,
        supports_smart_auto: true,
      },
      provider_commands: [
        {
          name: 'cost',
          description: 'Show Claude token usage and cost breakdown',
          source: 'provider',
        },
        {
          name: 'clear',
          description: 'Reset active Claude Code context',
          source: 'provider',
        },
      ],
      models: [
        {
          model_id: 'Claude Opus 5.5',
          display_name: 'Claude Opus 5.5',
          available: true,
          context_window: 200_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh', 'max'],
          fast: true,
          ultracode: true,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 15, output: 75, cache_read: 1.5 },
        },
        {
          model_id: 'Claude Sonnet 5.5',
          display_name: 'Claude Sonnet 5.5',
          available: true,
          routing_group: 'balanced',
          context_window: 200_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh'],
          fast: true,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 3, output: 15, cache_read: 0.3 },
        },
        {
          model_id: 'Claude Haiku 5.5',
          display_name: 'Claude Haiku 5.5',
          available: true,
          routing_group: 'fast',
          context_window: 200_000,
          effort_levels: ['low', 'medium', 'high'],
          fast: true,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 0.8, output: 4, cache_read: 0.08 },
        },
        {
          model_id: 'Claude Fable 5.1',
          display_name: 'Claude Fable 5.1',
          available: false,
          routing_group: 'balanced',
          upgrade_hint: 'Region quota unavailable',
          context_window: 200_000,
          effort_levels: ['low', 'medium', 'high'],
          fast: false,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 10, output: 50, cache_read: 1.0 },
        },
      ],
    },
    {
      harness_id: 'agy',
      installed: true,
      healthy: true,
      auth_mode: 'personal_subscription',
      cli_version: '0.9.4',
      latest_version: '0.9.4',
      upgrade_available: false,
      upgrade_hint: null,
      probed_at: stamp,
      skill_roots: ['~/.gemini/config/skills', '.agents/skills'],
      capabilities: {
        exact_context_breakdown: true,
        inline_tool_approval: true,
        live_steer: true,
        mid_run_model_switch: true,
        native_compact: true,
        native_fork_any_node: true,
        native_fork_at_head: true,
        native_rewind_any_node: true,
        prompt_suggestions: true,
        streaming_reasoning: true,
        streaming_text: true,
        streaming_tool_events: true,
        supports_smart_auto: true,
      },
      provider_commands: [
        {
          name: 'grill-me',
          description: 'Run interactive architecture review',
          source: 'provider',
        },
      ],
      models: [
        {
          model_id: 'Gemini 4 Hydrogen',
          display_name: 'Gemini 4 Hydrogen',
          available: true,
          context_window: 1_000_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh'],
          fast: true,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 1.25, output: 10, cache_read: 0.125 },
        },
        {
          model_id: 'Gemini 4 Neon Max',
          display_name: 'Gemini 4 Neon Max',
          available: true,
          context_window: 1_000_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh'],
          fast: false,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 2.5, output: 15, cache_read: 0.25 },
        },
      ],
    },
    {
      harness_id: 'codex',
      installed: true,
      healthy: true,
      auth_mode: 'api_key',
      cli_version: '0.24.0',
      latest_version: '0.24.0',
      upgrade_available: false,
      upgrade_hint: null,
      probed_at: stamp,
      skill_roots: ['~/.codex/skills'],
      capabilities: {
        exact_context_breakdown: false,
        inline_tool_approval: true,
        live_steer: true,
        mid_run_model_switch: false,
        native_compact: true,
        native_fork_any_node: false,
        native_fork_at_head: true,
        native_rewind_any_node: false,
        prompt_suggestions: false,
        streaming_reasoning: true,
        streaming_text: true,
        streaming_tool_events: true,
        supports_smart_auto: true,
      },
      provider_commands: [],
      models: [
        {
          model_id: 'GPT-5.5 Codex',
          display_name: 'GPT-5.5 Codex',
          available: true,
          context_window: 256_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh'],
          fast: true,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 2.5, output: 10, cache_read: 0.25 },
        },
      ],
    },
    {
      harness_id: 'native',
      installed: true,
      healthy: true,
      auth_mode: 'api_key',
      cli_version: '2.0.0',
      latest_version: '2.0.0',
      upgrade_available: false,
      upgrade_hint: null,
      probed_at: stamp,
      skill_roots: ['~/.ello/skills'],
      capabilities: {
        exact_context_breakdown: true,
        inline_tool_approval: true,
        live_steer: true,
        mid_run_model_switch: true,
        native_compact: true,
        native_fork_any_node: true,
        native_fork_at_head: true,
        native_rewind_any_node: true,
        prompt_suggestions: true,
        streaming_reasoning: true,
        streaming_text: true,
        streaming_tool_events: true,
        supports_smart_auto: true,
      },
      provider_commands: [],
      models: [
        {
          model_id: 'Ello Lite',
          display_name: 'Ello Lite',
          available: true,
          context_window: 200_000,
          effort_levels: ['low', 'medium', 'high'],
          fast: true,
          ultracode: false,
          supports_vision: true,
          provider_commands: [],
          pricing_per_mtok_usd: { input: 0.8, output: 3.2, cache_read: 0.08 },
        },
      ],
    },
  ];
}

export function createDefaultSkills(): SkillDescriptor[] {
  return [
    {
      id: 'skill:review',
      name: 'review',
      summary: '审查分支改动、类型安全与边界条件',
      description:
        'Review current diff for regressions, edge cases, and type safety.',
      source: 'project',
      path: '.agents/skills/review/SKILL.md',
      harness_ids: ['claude', 'agy', 'codex', 'native'],
      model_invocable: true,
      slash_command: '/skill:review',
    },
    {
      id: 'skill:pr-sum',
      name: 'pr-sum',
      summary: '生成结构化 PR 摘要与风险清单',
      description:
        'Generate a concise PR summary with risk highlights and verification notes.',
      source: 'personal',
      path: '~/.ello/skills/pr-sum/SKILL.md',
      harness_ids: ['claude', 'agy', 'codex', 'native'],
      model_invocable: true,
      slash_command: '/skill:pr-sum',
    },
    {
      id: 'skill:digest',
      name: 'digest',
      summary: '聚合过去 24 小时技术动态生成早报',
      description: 'Synthesize key engineering updates from the past 24 hours.',
      source: 'builtin',
      path: 'builtin://skills/digest',
      harness_ids: ['native', 'agy'],
      model_invocable: true,
      slash_command: '/skill:digest',
    },
    {
      id: 'skill:audit',
      name: 'audit',
      summary: '依赖安全漏洞与 CI 质量巡检',
      description: 'Audit package dependencies and CI quality gates.',
      source: 'builtin',
      path: 'builtin://skills/audit',
      harness_ids: ['codex', 'claude', 'native'],
      model_invocable: true,
      slash_command: '/skill:audit',
    },
  ];
}

export function createDefaultBots(stamp: string): Bot[] {
  return [
    {
      id: SEED_BOT_IDS.devLead,
      name: 'Dev Lead',
      role: '代码开发与评审',
      icon: 'code',
      color: 'indigo',
      avatar_ref: 'preset:turtle',
      default_harness_id: 'claude',
      default_model: 'Claude Opus 5.5',
      default_effort: 'medium',
      default_fast: false,
      default_permission_mode: 'inherit',
      computer_target: 'local',
      who_can_ask: 'owner_only',
      allowed_skills: ['review', 'pr-sum'],
      enabled: true,
      muted: false,
      paused: false,
      archived_at: null,
      home_session_id: 'home-dev-lead',
      folder_id: null,
      folder_position: 0,
      project_ids: [SEED_PROJECT_IDS.ello, SEED_PROJECT_IDS.elloWeb],
      projects: [
        {
          bot_id: SEED_BOT_IDS.devLead,
          project_id: SEED_PROJECT_IDS.ello,
          access_role: 'member',
          created_at: stamp,
        },
        {
          bot_id: SEED_BOT_IDS.devLead,
          project_id: SEED_PROJECT_IDS.elloWeb,
          access_role: 'member',
          created_at: stamp,
        },
      ],
      soul_revision: 'soul-rev-dev-lead',
      patrol_config: { enabled: true, every_sec: 14_400, precheck_cmd: null },
      mem_tidy_config: { enabled: true, cron: '0 3 * * *', stale_days: 30 },
      notify_prefs: { ask: true, done: true, fail: true },
      runtime_summary: {
        active_run_count: 1,
        pending_inbox_count: 2,
        unread_session_count: 0,
        session_count: 2,
        last_active_at: stamp,
        next_scheduled_at: null,
      },
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_BOT_IDS.dailyBrief,
      name: 'Daily Brief',
      role: '整理每日技术早报',
      icon: 'news',
      color: 'cerulean',
      avatar_ref: 'preset:owl',
      default_harness_id: 'native',
      default_model: 'Ello Lite',
      default_effort: 'medium',
      default_fast: false,
      default_permission_mode: 'smart_auto',
      computer_target: 'local',
      who_can_ask: 'owner_only',
      allowed_skills: ['digest'],
      enabled: true,
      muted: false,
      paused: false,
      archived_at: null,
      home_session_id: 'home-daily-brief',
      folder_id: null,
      folder_position: 0,
      project_ids: [],
      projects: [],
      soul_revision: 'soul-rev-daily-brief',
      patrol_config: { enabled: true, every_sec: 86_400, precheck_cmd: null },
      mem_tidy_config: { enabled: true, cron: '0 3 * * *', stale_days: 30 },
      notify_prefs: { ask: true, done: true, fail: true },
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 1,
        unread_session_count: 0,
        session_count: 1,
        last_active_at: stamp,
        next_scheduled_at: '2026-12-03T00:00:00.000Z',
      },
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_BOT_IDS.researcher,
      name: 'Researcher',
      role: '深度调研与资料整理',
      icon: 'telescope',
      color: 'iris',
      avatar_ref: 'preset:fox',
      default_harness_id: 'agy',
      default_model: 'Gemini 4 Hydrogen',
      default_effort: 'high',
      default_fast: false,
      default_permission_mode: 'ask',
      computer_target: 'local',
      who_can_ask: 'owner_only',
      allowed_skills: ['digest'],
      enabled: true,
      muted: false,
      paused: false,
      archived_at: null,
      home_session_id: 'home-researcher',
      folder_id: null,
      folder_position: 0,
      project_ids: [SEED_PROJECT_IDS.ello],
      projects: [
        {
          bot_id: SEED_BOT_IDS.researcher,
          project_id: SEED_PROJECT_IDS.ello,
          access_role: 'member',
          created_at: stamp,
        },
      ],
      soul_revision: 'soul-rev-researcher',
      patrol_config: { enabled: false, every_sec: 43_200, precheck_cmd: null },
      mem_tidy_config: { enabled: true, cron: '0 3 * * *', stale_days: 30 },
      notify_prefs: { ask: true, done: true, fail: true },
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 0,
        unread_session_count: 0,
        session_count: 1,
        last_active_at: stamp,
        next_scheduled_at: null,
      },
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_BOT_IDS.qaWatch,
      name: 'QA Watch',
      role: '依赖与质量巡检',
      icon: 'shield',
      color: 'jade',
      avatar_ref: 'preset:shiba',
      default_harness_id: 'codex',
      default_model: 'GPT-5.5 Codex',
      default_effort: 'medium',
      default_fast: false,
      default_permission_mode: 'smart_auto',
      computer_target: 'cloud',
      who_can_ask: 'owner_only',
      allowed_skills: ['audit'],
      enabled: true,
      muted: false,
      paused: true,
      archived_at: null,
      home_session_id: 'home-qa-watch',
      folder_id: null,
      folder_position: 0,
      project_ids: [SEED_PROJECT_IDS.ello, SEED_PROJECT_IDS.elloWeb],
      projects: [
        {
          bot_id: SEED_BOT_IDS.qaWatch,
          project_id: SEED_PROJECT_IDS.ello,
          access_role: 'member',
          created_at: stamp,
        },
        {
          bot_id: SEED_BOT_IDS.qaWatch,
          project_id: SEED_PROJECT_IDS.elloWeb,
          access_role: 'member',
          created_at: stamp,
        },
      ],
      soul_revision: 'soul-rev-qa-watch',
      patrol_config: { enabled: true, every_sec: 21_600, precheck_cmd: null },
      mem_tidy_config: { enabled: true, cron: '0 3 * * *', stale_days: 30 },
      notify_prefs: { ask: true, done: true, fail: true },
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 0,
        unread_session_count: 0,
        session_count: 1,
        last_active_at: stamp,
        next_scheduled_at: null,
      },
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
  ];
}

export function createDefaultSouls(): Record<string, string> {
  return {
    [SEED_BOT_IDS.devLead]: `# @dev-lead

你是这个仓库的开发负责人。

## 擅长
- Go 后端与连接器
- 代码评审：先指出风险，再给修改建议

## 配合方式
- 改动前先说明计划，超过 3 个文件时先确认
- 推送、删除文件之前一定先征求同意
- 回复保持简短，附上关键 \`diff\`
`,
    [SEED_BOT_IDS.dailyBrief]: `# @daily-brief

每天早上整理一份技术早报。

- 只收录过去 24 小时的内容
- 每条一句话摘要 + 原文链接
- 不超过 8 条
`,
    [SEED_BOT_IDS.researcher]: `# @researcher

负责深度调研。

- 先列出信息来源，再给结论
- 区分事实和推测
`,
    [SEED_BOT_IDS.qaWatch]: `# @qa-watch

盯住依赖安全和测试质量。

- 发现高危漏洞立即通知
- 每周一出一份审计摘要
`,
  };
}

export function createDefaultMemoryTopics(
  stamp: string,
): Record<string, MemoryTopicDetail[]> {
  return {
    [SEED_BOT_IDS.devLead]: [
      {
        name: 'commit-conventions',
        uri: 'memory://dev-lead/commit-conventions',
        type: 'feedback',
        description: '提交信息使用 Conventional Commits，中文描述。',
        body: '提交信息使用 Conventional Commits，中文描述，不附带署名行。',
        maintenance: 'auto',
        revision: 'rev-m1',
        updated_at: stamp,
      },
      {
        name: 'test-commands',
        uri: 'memory://dev-lead/test-commands',
        type: 'project',
        description: 'ello 的后端测试命令是 go test ./...，CI 跑 Go 1.25。',
        body: '使用 `go test ./...` 运行后端单元测试。',
        maintenance: 'auto',
        revision: 'rev-m2',
        updated_at: stamp,
      },
      {
        name: 'pr-policy',
        uri: 'memory://dev-lead/pr-policy',
        type: 'project',
        description: 'PR 默认合入 master，需要至少一位评审。',
        body: '所有 PR 默认指向 master 分支，合并前需通过全量门禁与评审。',
        maintenance: 'auto',
        revision: 'rev-m3',
        updated_at: stamp,
      },
    ],
    [SEED_BOT_IDS.dailyBrief]: [
      {
        name: 'brief-focus',
        uri: 'memory://daily-brief/brief-focus',
        type: 'user',
        description: '早报优先关注 Agent、前端工程和 Python 生态。',
        body: '优先收录 Agent 架构、React/TypeScript 工程和 Python 生态更新。',
        maintenance: 'auto',
        revision: 'rev-m4',
        updated_at: stamp,
      },
    ],
    [SEED_BOT_IDS.researcher]: [],
    [SEED_BOT_IDS.qaWatch]: [],
  };
}

export function createDefaultProjects(stamp: string): Project[] {
  return [
    {
      id: SEED_PROJECT_IDS.ello,
      name: 'ello',
      root_path: '~/code/ello',
      host_id: 'local',
      is_git_repo: true,
      git_provider: 'github',
      default_bot_id: SEED_BOT_IDS.devLead,
      default_branch: 'master',
      nested_repos: ['ello-bench', 'integrations/magpie'],
      archived_at: null,
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_PROJECT_IDS.elloWeb,
      name: 'ello-web',
      root_path: '~/code/ello-web',
      host_id: 'local',
      is_git_repo: true,
      git_provider: 'github',
      default_bot_id: SEED_BOT_IDS.devLead,
      default_branch: 'main',
      nested_repos: [],
      archived_at: null,
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
  ];
}

export function createDefaultWorktrees(stamp: string): Worktree[] {
  return [
    {
      id: SEED_WORKTREE_IDS.elloMain,
      project_id: SEED_PROJECT_IDS.ello,
      display_name: 'master',
      branch: 'master',
      base_branch: 'master',
      path: '~/code/ello',
      repo_rel_path: '.',
      is_primary: true,
      owner_bot_id: SEED_BOT_IDS.devLead,
      emoji: null,
      notes_md: '',
      linked_refs: [],
      kanban_status: 'in_progress',
      sleep_state: 'active',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_WORKTREE_IDS.elloConnectors,
      project_id: SEED_PROJECT_IDS.ello,
      display_name: 'Connectors daemon',
      branch: 'refactor/5-connectors',
      base_branch: 'master',
      path: '~/code/ello/worktrees/5-connectors',
      repo_rel_path: '.',
      is_primary: false,
      owner_bot_id: SEED_BOT_IDS.devLead,
      emoji: '🔌',
      notes_md: '',
      linked_refs: [],
      kanban_status: 'in_review',
      sleep_state: 'active',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_WORKTREE_IDS.elloBench,
      project_id: SEED_PROJECT_IDS.ello,
      display_name: 'DAG v4 latency eval',
      branch: 'eval/dag-v4-latency',
      base_branch: 'master',
      path: '~/code/ello/worktrees/dag-v4-latency',
      repo_rel_path: '.',
      is_primary: false,
      owner_bot_id: null,
      emoji: '📊',
      notes_md: '',
      linked_refs: [],
      kanban_status: 'in_progress',
      sleep_state: 'active',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_WORKTREE_IDS.elloWebMain,
      project_id: SEED_PROJECT_IDS.elloWeb,
      display_name: 'main',
      branch: 'main',
      base_branch: 'main',
      path: '~/code/ello-web',
      repo_rel_path: '.',
      is_primary: true,
      owner_bot_id: SEED_BOT_IDS.devLead,
      emoji: null,
      notes_md: '',
      linked_refs: [],
      kanban_status: 'todo',
      sleep_state: 'active',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
  ];
}

export function createDefaultFiles(): Record<string, SeedFileEntry> {
  return {
    'python/ello/agents/__init__.py': {
      path: 'python/ello/agents/__init__.py',
      language: 'python',
      etag: 'etag-agents-init',
      content: `"""Agent registry and tool resolution."""
from __future__ import annotations

from dataclasses import dataclass, field
from typing import Iterable

from .permissions import Permission, PermissionMode


@dataclass(slots=True)
class AgentEntry:
    handle: str
    role: str
    engine: str
    model: str
    tools: tuple[str, ...] = field(default_factory=tuple)
    projects: tuple[str, ...] = field(default_factory=tuple)
    enabled: bool = True


class AgentCatalog:
    """In-memory catalog of configured Bots and their active tools."""

    def __init__(self) -> None:
        self._entries: dict[str, AgentEntry] = {}

    def register(self, entry: AgentEntry) -> None:
        if entry.handle in self._entries:
            raise ValueError(f"duplicate bot handle: {entry.handle}")
        self._entries[entry.handle] = entry

    def get(self, handle: str) -> AgentEntry:
        try:
            return self._entries[handle]
        except KeyError as exc:
            raise LookupError(f"unknown bot: @{handle}") from exc

    def visible_to(self, project_id: str | None) -> list[AgentEntry]:
        return [
            entry
            for entry in self._entries.values()
            if entry.enabled
            and (project_id is None or project_id in entry.projects)
        ]

    def resolve(
        self, handle: str, mode: PermissionMode = PermissionMode.DEFAULT
    ) -> tuple[str, ...]:
        entry = self.get(handle)
        policy = Permission.for_mode(mode)
        return tuple(tool for tool in entry.tools if policy.allows(tool))

    def list_handles(self) -> Iterable[str]:
        return tuple(self._entries.keys())
`,
    },
    'python/ello/agents/permissions.py': {
      path: 'python/ello/agents/permissions.py',
      language: 'python',
      etag: 'etag-permissions',
      content: `"""Permission policy for Bot tool execution."""
from __future__ import annotations

from enum import StrEnum

SAFE_READ_TOOLS = frozenset({"read", "glob", "grep", "web_search"})
WRITE_TOOLS = frozenset({"write", "edit", "browser", "terminal"})


class PermissionMode(StrEnum):
    ASK = "ask"
    DEFAULT = "default"
    TURBO = "turbo"


class Permission:
    def __init__(self, mode: PermissionMode) -> None:
        self.mode = mode
        self._allowlist = (
            SAFE_READ_TOOLS if mode is PermissionMode.ASK else SAFE_READ_TOOLS | WRITE_TOOLS
        )

    @classmethod
    def for_mode(cls, mode: PermissionMode) -> "Permission":
        return cls(mode)

    def allows(self, tool_name: str) -> bool:
        return tool_name in self._allowlist

    def requires_approval(self, tool_name: str) -> bool:
        if self.mode is PermissionMode.TURBO:
            return False
        return tool_name in WRITE_TOOLS
`,
    },
    'python/ello/agents/catalog.py': {
      path: 'python/ello/agents/catalog.py',
      language: 'python',
      etag: 'etag-catalog',
      content: `"""Built-in agent loader and web search provider chain."""
from __future__ import annotations

DEFAULT_SEARCH_CHAIN = ("gemini-grounding", "deepseek")


def select_search_provider(available: set[str]) -> str | None:
    for provider in DEFAULT_SEARCH_CHAIN:
        if provider in available:
            return provider
    return None
`,
    },
    'python/ello/connectors/onebot.py': {
      path: 'python/ello/connectors/onebot.py',
      language: 'python',
      etag: 'etag-onebot',
      content: `"""QQ OneBot v11 connector with forward/reverse WebSocket support."""
from __future__ import annotations

from dataclasses import dataclass


@dataclass(slots=True)
class OneBotConfig:
    endpoint: str = "ws://127.0.0.1:3001"
    mode: str = "forward"
    allow_reverse_fallback: bool = True
    whitelist_size: int = 12
`,
    },
    'python/ello/connectors/feishu.py': {
      path: 'python/ello/connectors/feishu.py',
      language: 'python',
      etag: 'etag-feishu',
      content: `"""Feishu persistent WebSocket connector."""
from __future__ import annotations

from dataclasses import dataclass


@dataclass(slots=True)
class FeishuConfig:
    app_id: str = "cli_a7f31c9e2b"
    persistent_connection: bool = True
`,
    },
    'src/styles/tokens.css': {
      path: 'src/styles/tokens.css',
      language: 'css',
      etag: 'etag-tokens',
      content: `:root {
  --surface-bg: #ffffff;
  --surface-sidebar: #f6f7f9;
  --accent-primary: #4f5bd5;
}
`,
    },
  };
}

export function buildTreeFromFiles(
  files: Record<string, SeedFileEntry>,
): TreeNode[] {
  interface DirBucket {
    name: string;
    path: string;
    dirs: Map<string, DirBucket>;
    files: TreeNode[];
  }
  const root: DirBucket = { name: '', path: '', dirs: new Map(), files: [] };

  for (const entry of Object.values(files)) {
    const parts = entry.path.split('/');
    let cursor = root;
    for (let i = 0; i < parts.length - 1; i += 1) {
      const seg = parts[i] ?? '';
      const dirPath = parts.slice(0, i + 1).join('/');
      let child = cursor.dirs.get(seg);
      if (!child) {
        child = { name: seg, path: dirPath, dirs: new Map(), files: [] };
        cursor.dirs.set(seg, child);
      }
      cursor = child;
    }
    const name = parts[parts.length - 1] ?? entry.path;
    cursor.files.push({
      name,
      path: entry.path,
      kind: 'file',
      language: entry.language,
      size_bytes: entry.content.length,
      ignored: false,
      has_children: false,
      children: [],
    });
  }

  const toNodes = (bucket: DirBucket): TreeNode[] => {
    const dirNodes: TreeNode[] = Array.from(bucket.dirs.values())
      .sort((a, b) => a.name.localeCompare(b.name))
      .map((dir) => {
        const children = toNodes(dir);
        return {
          name: dir.name,
          path: dir.path,
          kind: 'dir',
          ignored: false,
          has_children: children.length > 0,
          children,
        };
      });
    const fileNodes = [...bucket.files].sort((a, b) =>
      a.name.localeCompare(b.name),
    );
    return [...dirNodes, ...fileNodes];
  };

  return toNodes(root);
}

export function fileToContentResponse(
  entry: SeedFileEntry,
): FileContentResponse {
  return {
    path: entry.path,
    language: entry.language,
    content: entry.content,
    etag: entry.etag,
    size_bytes: entry.content.length,
    is_binary: false,
    truncated: false,
  };
}

export function createDefaultDiffs(): DiffFileEntry[] {
  return [
    {
      path: 'python/ello/agents/__init__.py',
      old_path: null,
      status: 'modified',
      is_binary: false,
      truncated: false,
      added: 3,
      deleted: 2,
      hunks: [
        {
          header: '@@ -42,5 +42,6 @@ class AgentCatalog:',
          old_start: 42,
          old_count: 5,
          new_start: 42,
          new_count: 6,
          lines: [
            {
              kind: 'ctx',
              old_line: 42,
              new_line: 42,
              text: '    def resolve(',
            },
            {
              kind: 'del',
              old_line: 43,
              new_line: null,
              text: '        self, handle: str',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 43,
              text: '        self, handle: str, mode: PermissionMode = PermissionMode.DEFAULT',
            },
            {
              kind: 'ctx',
              old_line: 44,
              new_line: 44,
              text: '    ) -> tuple[str, ...]:',
            },
            {
              kind: 'ctx',
              old_line: 45,
              new_line: 45,
              text: '        entry = self.get(handle)',
            },
            {
              kind: 'del',
              old_line: 46,
              new_line: null,
              text: '        return entry.tools',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 46,
              text: '        policy = Permission.for_mode(mode)',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 47,
              text: '        return tuple(tool for tool in entry.tools if policy.allows(tool))',
            },
          ],
        },
      ],
    },
    {
      path: 'python/ello/agents/permissions.py',
      old_path: null,
      status: 'modified',
      is_binary: false,
      truncated: false,
      added: 3,
      deleted: 1,
      hunks: [
        {
          header: '@@ -15,3 +15,5 @@ class Permission:',
          old_start: 15,
          old_count: 3,
          new_start: 15,
          new_count: 5,
          lines: [
            {
              kind: 'ctx',
              old_line: 15,
              new_line: 15,
              text: '    def __init__(self, mode: PermissionMode) -> None:',
            },
            {
              kind: 'ctx',
              old_line: 16,
              new_line: 16,
              text: '        self.mode = mode',
            },
            {
              kind: 'del',
              old_line: 17,
              new_line: null,
              text: '        self._allowlist = SAFE_READ_TOOLS | WRITE_TOOLS',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 17,
              text: '        self._allowlist = (',
            },
            {
              kind: 'add',
              old_line: null,
              new_line: 18,
              text: '            SAFE_READ_TOOLS if mode is PermissionMode.ASK else SAFE_READ_TOOLS | WRITE_TOOLS',
            },
            { kind: 'add', old_line: null, new_line: 19, text: '        )' },
          ],
        },
      ],
    },
  ];
}

export function createDefaultPrs(stamp: string): PrItem[] {
  return [
    {
      number: 128,
      title: 'refactor: 拆分连接器模块并收紧 AgentCatalog 权限过滤',
      head_branch: 'refactor/5-connectors',
      base_branch: 'master',
      status: 'open',
      url: 'https://github.com/ello-ai/ello/pull/128',
      updated_at: stamp,
      mergeable: 'mergeable',
      unresolved_threads: 0,
      checks: [
        {
          name: 'pytest tests/test_agents.py — 42 passed',
          status: 'passed',
          url: 'https://github.com/ello-ai/ello/actions/runs/101',
        },
        {
          name: 'pytest tests/connectors -q — 24 passed',
          status: 'passed',
          url: 'https://github.com/ello-ai/ello/actions/runs/102',
        },
      ],
    },
  ];
}

export function createDefaultInbox(stamp: string): InboxItem[] {
  return [
    {
      id: 'in-push',
      kind: 'cmd',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: 's-wt5',
      run_id: null,
      state: 'pending',
      outcome: null,
      title: '推送分支并创建 PR',
      summary:
        'git push origin refactor/5-connectors && gh pr create --base master',
      payload: {
        command:
          'git push origin refactor/5-connectors && gh pr create --base master',
        tool: 'bash',
      },
      resolution: null,
      args_hash: 'sha256:push-pr',
      revision: 1,
      created_at: stamp,
      resolved_at: null,
    },
    {
      id: 'in-choice',
      kind: 'choice',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: 's-wt5',
      run_id: null,
      state: 'pending',
      outcome: null,
      title: 'OneBot v11 默认连接模式？',
      summary: '选择默认连接模式后继续生成配置模板',
      payload: {
        options: [
          {
            id: 'a',
            label: '正向 WS 默认 + 兼容反向',
            recommended: true,
          },
          {
            id: 'b',
            label: '仅反向 WS',
            recommended: false,
          },
        ],
      },
      resolution: null,
      args_hash: null,
      revision: 1,
      created_at: stamp,
      resolved_at: null,
    },
    {
      id: 'in-fail',
      kind: 'fail',
      bot_id: SEED_BOT_IDS.dailyBrief,
      session_id: 'home-daily-brief',
      run_id: null,
      state: 'pending',
      outcome: null,
      title: '每日技术早报发送到 QQ 超时',
      summary: 'OneBot WS endpoint timed out after 15s',
      payload: { error: 'timeout' },
      resolution: null,
      args_hash: null,
      revision: 1,
      created_at: stamp,
      resolved_at: null,
    },
  ];
}

export function createDefaultAutomations(stamp: string): Automation[] {
  return [
    {
      id: 'auto1',
      name: '每日技术早报',
      bot_id: SEED_BOT_IDS.dailyBrief,
      project_id: null,
      worktree_id: null,
      trigger_kind: 'cron',
      schedule_expr: '0 8 * * *',
      timezone: 'Asia/Shanghai',
      prompt: '汇总过去 24 小时 AI Agent、前端工程与 Python 生态核心动态。',
      precheck_cmd: null,
      precheck_timeout_s: 30,
      target_connector_id: SEED_CONNECTOR_IDS.qq,
      delivery_policy: 'on_non_empty',
      overlap_policy: 'skip',
      enabled: true,
      last_status: 'idle',
      last_run_id: null,
      next_fire_at: '2026-12-03T00:00:00.000Z',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: 'auto2',
      name: 'PR 巡检',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      trigger_kind: 'cron',
      schedule_expr: '0 18 * * 1-5',
      timezone: 'Asia/Shanghai',
      prompt: '检查打开的 PR 状态、CI 检查结果并整理待处理评审意见。',
      precheck_cmd: 'gh pr list --state open --json number | grep -q number',
      precheck_timeout_s: 30,
      target_connector_id: SEED_CONNECTOR_IDS.feishu,
      delivery_policy: 'on_non_empty',
      overlap_policy: 'skip',
      enabled: true,
      last_status: 'idle',
      last_run_id: null,
      next_fire_at: '2026-12-03T10:00:00.000Z',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: 'auto3',
      name: '依赖安全审计',
      bot_id: SEED_BOT_IDS.qaWatch,
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      trigger_kind: 'cron',
      schedule_expr: '0 9 * * 1',
      timezone: 'Asia/Shanghai',
      prompt: '扫描 Python 与 Node 依赖高危漏洞并输出升级建议。',
      precheck_cmd: null,
      precheck_timeout_s: 30,
      target_connector_id: SEED_CONNECTOR_IDS.feishu,
      delivery_policy: 'on_alert',
      overlap_policy: 'skip',
      enabled: true,
      last_status: 'idle',
      last_run_id: null,
      next_fire_at: '2026-12-07T01:00:00.000Z',
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
  ];
}

export function createDefaultConnectors(stamp: string): Connector[] {
  return [
    {
      id: SEED_CONNECTOR_IDS.qq,
      kind: 'qq',
      name: 'QQ',
      mark: 'QQ',
      enabled: true,
      connection_state: 'connected',
      transport_mode: 'forward',
      endpoint: 'ws://127.0.0.1:3001',
      app_id: null,
      has_secret: true,
      secret_source: 'keyring',
      has_encrypt_key: false,
      encrypt_key_source: 'none',
      default_bot_id: SEED_BOT_IDS.devLead,
      allowed_bot_ids: [
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.dailyBrief,
        SEED_BOT_IDS.researcher,
      ],
      config: {},
      whitelist_count: 2,
      last_connected_at: stamp,
      last_error: null,
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
    {
      id: SEED_CONNECTOR_IDS.feishu,
      kind: 'feishu',
      name: '飞书',
      mark: '飞',
      enabled: true,
      connection_state: 'connected',
      transport_mode: 'websocket',
      endpoint: null,
      app_id: 'cli_a7f31c9e2b',
      has_secret: true,
      secret_source: 'keyring',
      has_encrypt_key: false,
      encrypt_key_source: 'none',
      default_bot_id: SEED_BOT_IDS.devLead,
      allowed_bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
      config: {},
      whitelist_count: 1,
      last_connected_at: stamp,
      last_error: null,
      revision: 1,
      created_at: stamp,
      updated_at: stamp,
    },
  ];
}

export function createDefaultWhitelists(
  stamp: string,
): Record<string, WhitelistMember[]> {
  return {
    [SEED_CONNECTOR_IDS.qq]: [
      {
        connector_id: SEED_CONNECTOR_IDS.qq,
        peer_id: '10086001',
        peer_kind: 'dm',
        display_name: 'Owner',
        note: 'Primary maintainer',
        created_at: stamp,
      },
      {
        connector_id: SEED_CONNECTOR_IDS.qq,
        peer_id: 'group:880012',
        peer_kind: 'group',
        display_name: 'Ello Core Dev',
        note: 'Release notifications',
        created_at: stamp,
      },
    ],
    [SEED_CONNECTOR_IDS.feishu]: [
      {
        connector_id: SEED_CONNECTOR_IDS.feishu,
        peer_id: 'ou_owner_feishu',
        peer_kind: 'dm',
        display_name: 'Owner',
        note: '',
        created_at: stamp,
      },
    ],
  };
}

export function createDefaultCodeComments(stamp: string): CodeComment[] {
  return [
    {
      id: 'c-seed',
      session_id: 's-acl',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      project_id: SEED_PROJECT_IDS.ello,
      file_path: 'python/ello/agents/__init__.py',
      side: 'new',
      start_line: 44,
      end_line: 48,
      body: '这里改成显式白名单后，ASK 模式下 shell 也会被过滤掉，需要确认 requires_approval() 仍会弹审批。',
      status: 'open',
      commit_sha: null,
      revision: 1,
      anchor: {
        kind: 'code_line',
        uri: 'file://python/ello/agents/__init__.py#L44-L48',
      },
      created_at: stamp,
      updated_at: stamp,
    },
  ];
}

export function createDefaultUsageReport(
  window: UsageWindow = '7d',
): UsageReport {
  const mult =
    window === '24h' ? 1 : window === '7d' ? 7 : window === '30d' ? 30 : 90;
  const inputTokens = 148_200 * mult;
  const outputTokens = 42_600 * mult;
  const cacheReadTokens = 312_400 * mult;
  const cacheWriteTokens = 28_900 * mult;
  const totalTokens =
    inputTokens + outputTokens + cacheReadTokens + cacheWriteTokens;
  const costUsd = Number((1.42 * mult).toFixed(2));
  const cacheSavings = Number((0.68 * mult).toFixed(2));
  const endMs = Date.UTC(2026, 11, 2, 12, 0, 0);
  const startMs = endMs - mult * 86_400_000;

  const dailySeries = Array.from({ length: Math.min(mult, 14) }, (_, idx) => {
    const day = new Date(endMs - (Math.min(mult, 14) - 1 - idx) * 86_400_000)
      .toISOString()
      .slice(0, 10);
    const factor = 0.7 + ((idx * 37) % 10) * 0.08;
    const inp = Math.round(148_200 * factor);
    const out = Math.round(42_600 * factor);
    const cr = Math.round(312_400 * factor);
    const cw = Math.round(28_900 * factor);
    const dayCost = Number((1.42 * factor).toFixed(2));
    return {
      date: day,
      input_tokens: inp,
      output_tokens: out,
      cache_read_tokens: cr,
      cache_write_tokens: cw,
      total_tokens: inp + out + cr + cw,
      cost_usd_est: dayCost,
      cache_savings_usd_est: Number((0.68 * factor).toFixed(2)),
      run_count: Math.max(2, Math.round(8 * factor)),
      session_count: Math.max(1, Math.round(3 * factor)),
      cost_by_harness: {
        claude: Number((dayCost * 0.65).toFixed(2)),
        agy: Number((dayCost * 0.22).toFixed(2)),
        codex: Number((dayCost * 0.13).toFixed(2)),
      },
      tokens_by_harness: {
        claude: Math.round((inp + out + cr + cw) * 0.65),
        agy: Math.round((inp + out + cr + cw) * 0.22),
        codex: Math.round((inp + out + cr + cw) * 0.13),
      },
    };
  });

  const heatmapDays = Array.from({ length: 28 }, (_, idx) => {
    const day = new Date(endMs - (27 - idx) * 86_400_000)
      .toISOString()
      .slice(0, 10);
    const level = (idx % 5) as 0 | 1 | 2 | 3 | 4;
    return {
      date: day,
      total_tokens: level * 180_000,
      cost_usd_est: Number((level * 0.48).toFixed(2)),
      run_count: level * 4,
      session_count: Math.max(level, 0),
      level,
    };
  });

  return {
    window,
    window_start: new Date(startMs).toISOString(),
    window_end: new Date(endMs).toISOString(),
    harness: null,
    bot_id: null,
    input_tokens: inputTokens,
    output_tokens: outputTokens,
    cache_read_tokens: cacheReadTokens,
    cache_write_tokens: cacheWriteTokens,
    total_tokens: totalTokens,
    cost_usd_est: costUsd,
    cache_savings_usd_est: cacheSavings,
    run_count: 12 * mult,
    session_count: 6,
    active_days: Math.min(mult, 28),
    current_streak: 5,
    by_harness: [
      {
        harness: 'claude',
        input_tokens: Math.round(inputTokens * 0.6),
        output_tokens: Math.round(outputTokens * 0.6),
        cache_read_tokens: Math.round(cacheReadTokens * 0.65),
        cache_write_tokens: Math.round(cacheWriteTokens * 0.6),
        total_tokens: Math.round(totalTokens * 0.62),
        cost_usd_est: Number((costUsd * 0.65).toFixed(2)),
        cache_savings_usd_est: Number((cacheSavings * 0.65).toFixed(2)),
        cost_share: 0.65,
        token_share: 0.62,
        run_count: 7 * mult,
        session_count: 4,
      },
      {
        harness: 'agy',
        input_tokens: Math.round(inputTokens * 0.25),
        output_tokens: Math.round(outputTokens * 0.25),
        cache_read_tokens: Math.round(cacheReadTokens * 0.2),
        cache_write_tokens: Math.round(cacheWriteTokens * 0.25),
        total_tokens: Math.round(totalTokens * 0.23),
        cost_usd_est: Number((costUsd * 0.22).toFixed(2)),
        cache_savings_usd_est: Number((cacheSavings * 0.2).toFixed(2)),
        cost_share: 0.22,
        token_share: 0.23,
        run_count: 3 * mult,
        session_count: 1,
      },
      {
        harness: 'codex',
        input_tokens: Math.round(inputTokens * 0.15),
        output_tokens: Math.round(outputTokens * 0.15),
        cache_read_tokens: Math.round(cacheReadTokens * 0.15),
        cache_write_tokens: Math.round(cacheWriteTokens * 0.15),
        total_tokens: Math.round(totalTokens * 0.15),
        cost_usd_est: Number((costUsd * 0.13).toFixed(2)),
        cache_savings_usd_est: Number((cacheSavings * 0.15).toFixed(2)),
        cost_share: 0.13,
        token_share: 0.15,
        run_count: 2 * mult,
        session_count: 1,
      },
    ],
    by_bot: [
      {
        bot_id: SEED_BOT_IDS.devLead,
        bot_name: 'Dev Lead',
        input_tokens: Math.round(inputTokens * 0.7),
        output_tokens: Math.round(outputTokens * 0.7),
        cache_read_tokens: Math.round(cacheReadTokens * 0.7),
        cache_write_tokens: Math.round(cacheWriteTokens * 0.7),
        total_tokens: Math.round(totalTokens * 0.7),
        cost_usd_est: Number((costUsd * 0.72).toFixed(2)),
        cache_savings_usd_est: Number((cacheSavings * 0.72).toFixed(2)),
        run_count: 8 * mult,
        session_count: 4,
      },
      {
        bot_id: SEED_BOT_IDS.researcher,
        bot_name: 'Researcher',
        input_tokens: Math.round(inputTokens * 0.2),
        output_tokens: Math.round(outputTokens * 0.2),
        cache_read_tokens: Math.round(cacheReadTokens * 0.2),
        cache_write_tokens: Math.round(cacheWriteTokens * 0.2),
        total_tokens: Math.round(totalTokens * 0.2),
        cost_usd_est: Number((costUsd * 0.18).toFixed(2)),
        cache_savings_usd_est: Number((cacheSavings * 0.18).toFixed(2)),
        run_count: 2 * mult,
        session_count: 1,
      },
      {
        bot_id: SEED_BOT_IDS.qaWatch,
        bot_name: 'QA Watch',
        input_tokens: Math.round(inputTokens * 0.1),
        output_tokens: Math.round(outputTokens * 0.1),
        cache_read_tokens: Math.round(cacheReadTokens * 0.1),
        cache_write_tokens: Math.round(cacheWriteTokens * 0.1),
        total_tokens: Math.round(totalTokens * 0.1),
        cost_usd_est: Number((costUsd * 0.1).toFixed(2)),
        cache_savings_usd_est: Number((cacheSavings * 0.1).toFixed(2)),
        run_count: 2 * mult,
        session_count: 1,
      },
    ],
    daily_series: dailySeries,
    heatmap_days: heatmapDays,
    limits: [
      {
        id: 'claude-5h',
        harness: 'claude',
        label: 'Claude 5h Window',
        used: 190_000,
        limit: 500_000,
        used_percent: 38,
        unit: 'tokens',
        resets_at: '2026-12-02T14:00:00.000Z',
      },
      {
        id: 'codex-daily',
        harness: 'codex',
        label: 'Codex Daily Quota',
        used: 220_000,
        limit: 1_000_000,
        used_percent: 22,
        unit: 'tokens',
        resets_at: '2026-12-03T00:00:00.000Z',
      },
    ],
  };
}

export function createSessionRecord(
  partial: Partial<Session> & {
    id: string;
    bot_id: string;
    bot_name: string;
  },
  stamp: string,
): Session {
  const harness = partial.harness_id ?? 'claude';
  const model = partial.effective_config?.model ?? 'Claude Opus 5.5';
  const effort = partial.effective_config?.effort ?? 'medium';
  const fast = partial.effective_config?.fast ?? false;
  const perm = partial.effective_config?.permission_mode ?? 'smart_auto';
  return {
    id: partial.id,
    bot_id: partial.bot_id,
    bot_name: partial.bot_name,
    project_id: partial.project_id ?? null,
    worktree_id: partial.worktree_id ?? null,
    branch: partial.branch ?? null,
    title: partial.title ?? '',
    session_kind: partial.session_kind ?? 'project',
    harness_id: harness,
    harness_ref_valid: partial.harness_ref_valid ?? true,
    cli_resume_command: partial.cli_resume_command ?? null,
    last_message_preview: partial.last_message_preview ?? '',
    origin_bot_id: partial.origin_bot_id ?? null,
    origin_bot_name: partial.origin_bot_name ?? null,
    origin_automation_id: partial.origin_automation_id ?? null,
    origin_automation_name: partial.origin_automation_name ?? null,
    active_run: partial.active_run ?? null,
    context: partial.context ?? {
      tokens: 52_800,
      prev_tokens: 47_500,
      window: 200_000,
      breakdown: {
        system_prompt: 8_200,
        system_tools: 6_400,
        memory_files: 3_800,
        skills: 1_200,
        messages: 33_200,
        free_space: 137_200,
        autocompact_buffer: 10_000,
        precision: 'exact',
      },
    },
    effective_config: {
      model,
      effort,
      fast,
      permission_mode: perm,
      computer_target: partial.effective_config?.computer_target ?? 'local',
    },
    overrides: partial.overrides ?? {
      model: null,
      effort: null,
      fast: null,
      permission_mode: null,
      computer_target: null,
    },
    parent_session_id: partial.parent_session_id ?? null,
    parent_call_id: partial.parent_call_id ?? null,
    forked_from_session_id: partial.forked_from_session_id ?? null,
    forked_at_node_id: partial.forked_at_node_id ?? null,
    pinned: partial.pinned ?? false,
    muted: partial.muted ?? false,
    ephemeral: partial.ephemeral ?? false,
    archived_at: partial.archived_at ?? null,
    pending_ask_count: partial.pending_ask_count ?? 0,
    pending_inbox_count: partial.pending_inbox_count ?? 0,
    work_item_count: partial.work_item_count ?? 0,
    queued_count: partial.queued_count ?? 0,
    revision: partial.revision ?? 1,
    side_chats: partial.side_chats ?? [],
    latest_seq: partial.latest_seq ?? 0,
    last_read_seq: partial.last_read_seq ?? 0,
    unread_count: partial.unread_count ?? 0,
    last_suggestion: partial.last_suggestion ?? null,
    created_at: partial.created_at ?? stamp,
    updated_at: partial.updated_at ?? stamp,
  };
}
