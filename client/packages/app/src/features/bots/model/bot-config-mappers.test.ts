import { describe, expect, it } from 'vitest';

import {
  AVATAR_ACCEPT_ATTR,
  buildBotConfigConnectors,
  buildTransferTargetOptions,
  computeNextAllowedSkills,
  computeNextGitHubPolicy,
  formatContextWindowLabel,
  GITHUB_POLICY_VIRTUAL_CONNECTOR_ID,
  inferModelProviderMeta,
  isAllowedAvatarMime,
  isRetryableBotRevisionConflict,
  KEEP_READONLY_TRANSFER_ID,
  mapBotFoldersToOptions,
  mapBotToConfigProfile,
  mapHarnessesToConfigOptions,
  mapHarnessesToModelOptions,
  mapProfilePatchToUpdateBotInput,
  mapProjectsToConfigItems,
  mapSkillsToConfigItems,
  mergeProfilePatch,
  parseMemoryIndexFacts,
  removeMemoryFactLine,
  restoreMemoryFactLine,
  sanitizeBotAvatarRef,
  validateMemoryTopicSlug,
} from './bot-config-mappers';

import {
  ApiError,
  type Bot,
  type Connector,
  type GitHubConnectorStatusView,
  type HarnessInfo,
  type Project,
  type SkillDescriptor,
} from '@/lib/api';

function makeBot(overrides: Partial<Bot> & { id: string; name: string }): Bot {
  return {
    allowed_skills: [],
    archived_at: null,
    avatar_ref: 'preset:lead',
    color: 'indigo',
    computer_target: 'local',
    created_at: '2026-12-01T00:00:00Z',
    default_effort: 'high',
    default_fast: false,
    default_harness_id: 'claude',
    default_model: 'claude-opus-4-6',
    default_permission_mode: 'accept_edits',
    enabled: true,
    fallback_model: null,
    folder_id: null,
    folder_position: 0,
    home_session_id: null,
    icon: 'code',
    mem_tidy_config: { cron: '0 3 * * *', enabled: true, stale_days: 30 },
    muted: false,
    notify_prefs: { ask: true, done: true, fail: true },
    paused: false,
    project_ids: [],
    projects: [],
    revision: 1,
    role: 'Engineer',
    runtime_summary: {
      active_run_count: 0,
      pending_inbox_count: 0,
      session_count: 3,
      unread_session_count: 0,
    },
    soul_revision: 'rev1',
    updated_at: '2026-12-20T00:00:00Z',
    who_can_ask: 'owner_only',
    ...overrides,
  };
}

function makeConnector(
  overrides: Partial<Connector> & { id: string; kind: string; name: string },
): Connector {
  return {
    allowed_bot_ids: [],
    app_id: null,
    config: {},
    connection_state: 'connected',
    created_at: '2026-12-01T00:00:00Z',
    default_bot_id: null,
    enabled: true,
    encrypt_key_source: 'none',
    endpoint: null,
    has_encrypt_key: false,
    has_secret: false,
    last_error: null,
    mark: '',
    revision: 1,
    secret_source: 'none',
    transport_mode: 'polling',
    updated_at: '2026-12-20T00:00:00Z',
    whitelist_count: 0,
    ...overrides,
  };
}

describe('bot-config-mappers (Node pure logic)', () => {
  it('transitions GitHub policy cleanly from mode="all" to allowlist excluding target bot, and toggles allowlist membership', () => {
    const allBots = [
      makeBot({ id: 'bot_a', name: 'lead' }),
      makeBot({ id: 'bot_b', name: 'developer' }),
      makeBot({ id: 'bot_c', name: 'reviewer' }),
      makeBot({
        id: 'bot_archived',
        name: 'archived-bot',
        archived_at: '2026-12-10T00:00:00Z',
      }),
    ];

    // mode="all" -> disabling bot_a switches to allowlist with all other non-archived bots
    expect(
      computeNextGitHubPolicy(
        { mode: 'all', allowed_bot_ids: [] },
        'bot_a',
        false,
        allBots,
      ),
    ).toEqual({
      mode: 'allowlist',
      allowed_bot_ids: ['bot_b', 'bot_c'],
    });

    // null policy defaults to mode="all"
    expect(computeNextGitHubPolicy(null, 'bot_b', false, allBots)).toEqual({
      mode: 'allowlist',
      allowed_bot_ids: ['bot_a', 'bot_c'],
    });

    // allowlist -> re-enabling bot_a appends deduplicated
    expect(
      computeNextGitHubPolicy(
        { mode: 'allowlist', allowed_bot_ids: ['bot_b', 'bot_c'] },
        'bot_a',
        true,
        allBots,
      ),
    ).toEqual({
      mode: 'allowlist',
      allowed_bot_ids: ['bot_b', 'bot_c', 'bot_a'],
    });

    // allowlist -> disabling bot_b removes only bot_b
    expect(
      computeNextGitHubPolicy(
        { mode: 'allowlist', allowed_bot_ids: ['bot_b', 'bot_c'] },
        'bot_b',
        false,
        allBots,
      ),
    ).toEqual({
      mode: 'allowlist',
      allowed_bot_ids: ['bot_c'],
    });
  });

  it('builds strictly GitHub + Feishu connectors even when DB has no kind="github" row and strips unsupported kinds', () => {
    const feishu = makeConnector({
      id: 'conn_feishu_1',
      kind: 'feishu',
      name: '飞书办公',
      app_id: 'cli_abc123',
      allowed_bot_ids: ['bot_a'],
    });
    const unsupportedSlack = makeConnector({
      id: 'conn_slack_1',
      kind: 'slack',
      name: 'Slack',
      allowed_bot_ids: ['bot_a'],
    });
    const unsupportedQq = makeConnector({
      id: 'conn_qq_1',
      kind: 'qq',
      name: 'QQ',
      allowed_bot_ids: ['bot_a'],
    });

    // Case 1: No GitHub row in DB, policy defaults to mode="all"
    const withoutGhRow = buildBotConfigConnectors({
      botId: 'bot_a',
      connectors: [feishu, unsupportedSlack, unsupportedQq],
      githubPolicy: { mode: 'all', allowed_bot_ids: [] },
      githubStatus: null,
    });
    expect(withoutGhRow.map((c) => c.kind)).toEqual(['github', 'feishu']);
    expect(withoutGhRow[0]).toMatchObject({
      id: GITHUB_POLICY_VIRTUAL_CONNECTOR_ID,
      kind: 'github',
      connectionState: 'connected',
      allowed: true,
    });
    expect(withoutGhRow[1]).toMatchObject({
      id: 'conn_feishu_1',
      kind: 'feishu',
      allowed: true,
    });

    // Case 2: GitHub row exists with gh CLI status ready
    const ghConn = makeConnector({
      id: 'conn_gh_1',
      kind: 'github',
      name: 'GitHub',
      connection_state: 'disconnected',
    });
    const ghStatus: GitHubConnectorStatusView = {
      ok: true,
      auth_mode: 'gh_cli',
      host: 'github.com',
      active_user: 'LunaY77',
      active_watches: 0,
      transport_mode: 'polling',
      accounts: [],
      scope_checks: [],
      refresh_commands: {},
      repo_mappings: [],
      webhook_path: '/v1/connectors/conn_gh_1/webhooks/github',
    };
    const withGhRow = buildBotConfigConnectors({
      botId: 'bot_a',
      connectors: [ghConn, feishu],
      githubPolicy: { mode: 'allowlist', allowed_bot_ids: ['bot_b'] },
      githubStatus: ghStatus,
    });
    expect(withGhRow[0]).toMatchObject({
      id: 'conn_gh_1',
      connectionState: 'connected',
      transportSummary: 'gh CLI · @LunaY77 (github.com)',
      allowed: false,
    });
  });

  it('parses MEMORY.md facts with stable content IDs and supports lossless remove + restore', () => {
    const raw = [
      '# Memory',
      '',
      '- 2026-12-17 Owner locked CLI-Parity as North Star · from: owner',
      '- [architecture](architecture.md) — Core Go control plane',
      '- Keep all PR commits free of Co-Authored-By trailers',
    ].join('\n');

    const entries = parseMemoryIndexFacts(raw);
    expect(entries).toHaveLength(3);
    expect(entries[0]?.fact).toMatchObject({
      date: '2026-12-17',
      text: 'Owner locked CLI-Parity as North Star',
      source: 'owner',
    });
    expect(entries[1]?.fact).toMatchObject({
      date: '—',
      text: 'architecture — Core Go control plane',
    });
    expect(entries[2]?.fact).toMatchObject({
      date: '—',
      text: 'Keep all PR commits free of Co-Authored-By trailers',
      source: 'MEMORY.md',
    });

    const first = entries[0];
    const secondIdBefore = entries[1]?.fact.id;
    const thirdIdBefore = entries[2]?.fact.id;
    expect(first).toBeDefined();
    if (!first) return;

    const afterRemove = removeMemoryFactLine(
      raw,
      first.rawLine,
      first.lineIndex,
    );
    const remainingEntries = parseMemoryIndexFacts(afterRemove);
    // Removing line 0 must NOT shift IDs of remaining lines so Undo bar stays open
    expect(remainingEntries.map((e) => e.fact.id)).toEqual([
      secondIdBefore,
      thirdIdBefore,
    ]);
    expect(afterRemove).toContain('# Memory');

    const restored = restoreMemoryFactLine(
      afterRemove,
      first.rawLine,
      first.lineIndex,
    );
    expect(restored).toBe(raw);
    // Idempotent restore
    expect(
      restoreMemoryFactLine(restored, first.rawLine, first.lineIndex),
    ).toBe(raw);
  });

  it('maps harnesses, 38-style multi-provider models, folders, projects, skills, and patches accurately', () => {
    const defaultCaps = {
      exact_context_breakdown: true,
      inline_tool_approval: true,
      live_steer: true,
      mid_run_model_switch: true,
      native_compact: true,
      native_fork_any_node: false,
      native_fork_at_head: true,
      native_rewind_any_node: false,
      prompt_suggestions: false,
      streaming_reasoning: true,
      streaming_text: true,
      streaming_tool_events: true,
      supports_smart_auto: false,
    };

    const harnesses: HarnessInfo[] = [
      {
        harness_id: 'claude',
        installed: true,
        healthy: true,
        cli_version: '2.1.4',
        auth_mode: 'personal_subscription',
        capabilities: defaultCaps,
        models: [
          {
            model_id: 'claude-opus-4-6',
            display_name: 'Claude Opus 4.6',
            available: true,
            context_window: 1_000_000,
            effort_levels: ['low', 'medium', 'high', 'xhigh'],
            fast: true,
            provider_commands: [],
            supports_vision: true,
            ultracode: false,
          },
          {
            model_id: 'kimi-code-cn/k3.1-pro[1m]',
            display_name: 'Kimi K3.1 Pro',
            available: true,
            context_window: 1_000_000,
            effort_levels: ['medium', 'high'],
            fast: false,
            provider_commands: [],
            supports_vision: false,
            ultracode: false,
          },
        ],
        probed_at: '2026-12-23T00:00:00Z',
        provider_commands: [],
        skill_roots: [],
        upgrade_available: false,
      },
      {
        harness_id: 'codex',
        installed: false,
        healthy: false,
        auth_mode: 'unknown',
        capabilities: defaultCaps,
        models: [
          {
            model_id: 'gpt-5.3-codex',
            display_name: 'GPT-5.3 Codex',
            available: true,
            context_window: 200_000,
            effort_levels: ['minimal', 'medium', 'ultra'],
            fast: false,
            provider_commands: [],
            supports_vision: false,
            ultracode: false,
          },
        ],
        probed_at: '2026-12-23T00:00:00Z',
        provider_commands: [],
        skill_roots: [],
        upgrade_available: false,
      },
    ];

    const harnessOpts = mapHarnessesToConfigOptions(harnesses, 'claude');
    expect(harnessOpts.map((h) => h.name)).toEqual(['Claude Code', 'Codex']);

    const bot = makeBot({
      id: 'bot_dev',
      name: '@developer',
      default_harness_id: 'claude',
      default_model: 'claude-opus-4-6',
      fallback_model: 'zai/glm-5.4[1m]',
      project_ids: ['proj_1'],
      projects: [
        {
          bot_id: 'bot_dev',
          project_id: 'proj_1',
          access_role: 'readonly',
          created_at: '2026-12-01T00:00:00Z',
        },
      ],
    });
    const modelOpts = mapHarnessesToModelOptions(harnesses, bot);
    expect(modelOpts.map((m) => m.id)).toContain('claude-opus-4-6');
    expect(modelOpts.map((m) => m.id)).toContain('kimi-code-cn/k3.1-pro[1m]');
    expect(modelOpts.map((m) => m.id)).toContain('zai/glm-5.4[1m]');
    expect(inferModelProviderMeta('zai/glm-5.4[1m]').iconKind).toBe('zhipu');
    expect(formatContextWindowLabel(200_000)).toBe('200K');
    expect(formatContextWindowLabel(1_000_000)).toBe('1M');

    const projects: Project[] = [
      {
        id: 'proj_1',
        name: 'ello',
        root_path: '/Users/dev/ello',
        host_id: 'local',
        is_git_repo: true,
        nested_repos: [],
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
        revision: 1,
      },
      {
        id: 'proj_2',
        name: 'docs',
        root_path: '/Users/dev/docs',
        host_id: 'local',
        is_git_repo: true,
        nested_repos: [],
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
        revision: 1,
      },
    ];
    expect(mapProjectsToConfigItems(projects, bot)).toEqual([
      {
        id: 'proj_1',
        name: 'ello',
        rootPath: '/Users/dev/ello',
        linked: true,
        accessRole: 'readonly',
      },
      {
        id: 'proj_2',
        name: 'docs',
        rootPath: '/Users/dev/docs',
        linked: false,
        accessRole: 'member',
      },
    ]);

    const skills: SkillDescriptor[] = [
      {
        id: 'builtin:github-issues',
        name: 'github-issues',
        slash_command: '/github-issues',
        source: 'builtin',
        description: '',
        harness_ids: ['claude'],
        model_invocable: true,
        path: '/skills/github-issues',
        summary: '',
      },
    ];
    expect(
      mapSkillsToConfigItems(skills, ['builtin:github-issues'])[0]?.enabled,
    ).toBe(true);
    expect(
      computeNextAllowedSkills(
        skills,
        ['builtin:github-issues'],
        'builtin:github-issues',
        false,
      ),
    ).toEqual([]);

    const merged = mergeProfilePatch(
      { paused: true, notifyPrefs: { ask: true, done: false, fail: true } },
      { muted: true, role: 'Lead' },
    );
    expect(mapProfilePatchToUpdateBotInput(merged)).toEqual({
      paused: true,
      enabled: false,
      muted: true,
      role: 'Lead',
      notify_prefs: { ask: true, done: false, fail: true },
    });

    const folders = mapBotFoldersToOptions([
      {
        id: 'f2',
        name: 'Second',
        position: 2,
        revision: 1,
        created_at: '',
        updated_at: '',
      },
      {
        id: 'f1',
        name: 'First',
        position: 1,
        revision: 1,
        created_at: '',
        updated_at: '',
      },
    ]);
    expect(folders.map((f) => f.id)).toEqual(['f1', 'f2', '']);

    const targets = buildTransferTargetOptions([bot], bot.id);
    expect(targets.map((t) => t.id)).toEqual([KEEP_READONLY_TRANSFER_ID]);
  });

  it('P1-1: enforces strict raster avatar MIME whitelist and sanitizes malicious avatar_ref payloads', () => {
    expect(AVATAR_ACCEPT_ATTR).toBe(
      'image/png,image/jpeg,image/webp,image/gif',
    );
    expect(isAllowedAvatarMime('image/png')).toBe(true);
    expect(isAllowedAvatarMime('IMAGE/JPEG')).toBe(true);
    expect(isAllowedAvatarMime('image/webp')).toBe(true);
    expect(isAllowedAvatarMime('image/gif')).toBe(true);
    expect(isAllowedAvatarMime('image/svg+xml')).toBe(false);
    expect(isAllowedAvatarMime('')).toBe(false);
    expect(isAllowedAvatarMime(null)).toBe(false);
    expect(isAllowedAvatarMime('text/html')).toBe(false);

    // Safe avatar references
    expect(sanitizeBotAvatarRef('preset:turtle')).toBe('preset:turtle');
    expect(sanitizeBotAvatarRef('preset:backend-reviewer')).toBe(
      'preset:backend-reviewer',
    );
    expect(sanitizeBotAvatarRef('data:image/png;base64,iVBORw0KGgo=')).toBe(
      'data:image/png;base64,iVBORw0KGgo=',
    );
    expect(
      sanitizeBotAvatarRef('https://avatars.githubusercontent.com/u/1'),
    ).toBe('https://avatars.githubusercontent.com/u/1');
    expect(sanitizeBotAvatarRef('http://127.0.0.1:8080/avatar.png')).toBe(
      'http://127.0.0.1:8080/avatar.png',
    );
    expect(sanitizeBotAvatarRef('/assets/bot-lead.png')).toBe(
      '/assets/bot-lead.png',
    );

    // Malicious / disallowed payloads must be scrubbed to null
    expect(
      sanitizeBotAvatarRef('data:image/svg+xml;base64,PHN2Zz48L3N2Zz4='),
    ).toBeNull();
    expect(
      sanitizeBotAvatarRef('data:image/svg+xml,<svg onload=alert(1)>'),
    ).toBeNull();
    expect(sanitizeBotAvatarRef('data:image/png;base64,')).toBeNull();
    expect(sanitizeBotAvatarRef('javascript:alert(1)')).toBeNull();
    expect(sanitizeBotAvatarRef('blob:https://example.com/123')).toBeNull();
    expect(sanitizeBotAvatarRef('file:///etc/passwd')).toBeNull();
    expect(sanitizeBotAvatarRef('http://evil.example/avatar.png')).toBeNull();
    expect(
      sanitizeBotAvatarRef('https://user:pass@evil.example/avatar.png'),
    ).toBeNull();
    expect(sanitizeBotAvatarRef('/assets/../secret.png')).toBeNull();
    expect(sanitizeBotAvatarRef('/assets/xss.svg')).toBeNull();
    expect(sanitizeBotAvatarRef('https:///@evil.com/a.png')).toBeNull();
    expect(sanitizeBotAvatarRef('http:///localhost/a.png')).toBeNull();
    expect(sanitizeBotAvatarRef('https://@cdn.example.com/a.png')).toBeNull();
    expect(
      sanitizeBotAvatarRef('https://example.com/a.png);background:red'),
    ).toBeNull();
    expect(sanitizeBotAvatarRef('PRESET:LEAD')).toBe('preset:lead');

    // Render & PATCH mappers scrub untrusted avatar_ref
    const maliciousBot = makeBot({
      id: 'bot_xss',
      name: 'xss',
      avatar_ref: 'data:image/svg+xml;base64,PHN2Zz4=',
    });
    expect(mapBotToConfigProfile(maliciousBot).avatarRef).toBeNull();
    expect(
      mapProfilePatchToUpdateBotInput({ avatarRef: 'javascript:alert(1)' })
        .avatar_ref,
    ).toBeNull();
  });

  it('retries ONLY common.revision_conflict 409s and excludes common.conflict / non-version 409s', () => {
    expect(
      isRetryableBotRevisionConflict(
        new ApiError(
          409,
          'common.revision_conflict',
          'Revision mismatch',
          undefined,
          true,
        ),
      ),
    ).toBe(true);
    expect(
      isRetryableBotRevisionConflict(
        new ApiError(
          409,
          'common.conflict',
          'Bot name already exists',
          undefined,
          false,
        ),
      ),
    ).toBe(false);
    // Even if retryable were true, non-version conflict is never retried blindly
    expect(
      isRetryableBotRevisionConflict(
        new ApiError(
          409,
          'common.conflict',
          'Bot name already exists',
          undefined,
          true,
        ),
      ),
    ).toBe(false);
    expect(
      isRetryableBotRevisionConflict(
        new ApiError(
          409,
          'common.idempotency_conflict',
          'Idempotency key mismatch',
          undefined,
          false,
        ),
      ),
    ).toBe(false);
    expect(
      isRetryableBotRevisionConflict(
        new ApiError(
          500,
          'common.internal_error',
          'Internal error',
          undefined,
          false,
        ),
      ),
    ).toBe(false);
  });

  it('P2-1: aligns topic slug validation 1:1 with Go ValidateTopicName (64-char max + reserved names)', () => {
    expect(validateMemoryTopicSlug('a')).toEqual({ ok: true, slug: 'a' });
    expect(validateMemoryTopicSlug(`${'a'.repeat(64)}.md`)).toEqual({
      ok: true,
      slug: 'a'.repeat(64),
    });
    expect(validateMemoryTopicSlug('Release_Notes-2026.md')).toEqual({
      ok: true,
      slug: 'release_notes-2026',
    });

    // > 64 chars or invalid pattern
    expect(validateMemoryTopicSlug('a'.repeat(65))).toEqual({
      ok: false,
      reason: 'pattern',
    });
    expect(validateMemoryTopicSlug('-leading-dash')).toEqual({
      ok: false,
      reason: 'pattern',
    });
    expect(validateMemoryTopicSlug('中文主题')).toEqual({
      ok: false,
      reason: 'pattern',
    });

    // Go reserved topic names & Windows reserved device names
    for (const reserved of [
      'memory',
      'SOUL.md',
      'index',
      'inferred',
      'snapshots',
      'con',
      'prn',
      'aux',
      'nul',
      'com1',
      'com9',
      'lpt1',
      'lpt9',
    ]) {
      expect(validateMemoryTopicSlug(reserved), reserved).toEqual({
        ok: false,
        reason: 'reserved',
      });
    }
  });
});
