import { describe, expect, it } from 'vitest';

import {
  buildProviderSlashCommands,
  buildTriSuggestItems,
  computeExactContextStats,
  DEFAULT_COMPOSER_SKILLS,
  DEFAULT_HARNESS_CAPABILITIES,
  defaultEffortForModel,
  findComposerTriTrigger,
  formatExactTokens,
  formatSegmentDisplayLabel,
  formatTokenDisplayLabel,
  normalizeEffortForCapability,
  normalizePastedSegmentSpacing,
  normalizePermissionMode,
  parsePlainTextToSegments,
  resolveModelCapability,
  segmentsToPlainText,
  segmentsToTiptapContent,
  segmentToTokenAttrs,
  serializeComposerJson,
  stripTokenTriggerPrefix,
  toSessionMetaPermission,
  type ComposerChatRef,
  type ComposerSegment,
} from './index';

import { FakeBackend } from '@/testing/fake-backend';

describe('composer library', () => {
  it('serializes ordered multi-@bot interleaved segments and round-trips losslessly', () => {
    const segments: ComposerSegment[] = [
      { type: 'text', text: 'Ask ' },
      { type: 'bot_mention', bot_id: 'reviewer', handle: 'reviewer' },
      { type: 'text', text: ' to check ' },
      {
        type: 'file_mention',
        path: 'python/ello/agents/permissions.py',
        label: 'permissions.py',
      },
      { type: 'text', text: ' then ' },
      { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
      { type: 'text', text: ' apply ' },
      {
        type: 'skill_ref',
        skill_id: 'code-review',
        name: 'code-review',
        source: 'project',
      },
      { type: 'text', text: ' with ' },
      { type: 'slash_command', command: '/plan', source: 'builtin' },
    ];

    const doc = segmentsToTiptapContent(segments);
    const result = serializeComposerJson(doc);

    expect(result.segments).toEqual(segments);
    expect(result.mentionedBotIds).toEqual(['reviewer', 'coder']);
    expect(result.plainText).toBe(
      'Ask @reviewer to check @python/ello/agents/permissions.py then @coder apply $code-review with /plan',
    );
    expect(result.hasContent).toBe(true);
  });

  it('strips all leading trigger symbols (@, /, $, #) from rendered chip display labels while preserving structured wire values', () => {
    expect(stripTokenTriggerPrefix('@dev-lead')).toBe('dev-lead');
    expect(stripTokenTriggerPrefix('@src/foo.ts')).toBe('src/foo.ts');
    expect(stripTokenTriggerPrefix('#Sprint Review')).toBe('Sprint Review');
    expect(stripTokenTriggerPrefix('/plan')).toBe('plan');
    expect(stripTokenTriggerPrefix('/skill:code-review')).toBe(
      'skill:code-review',
    );
    expect(stripTokenTriggerPrefix('$code-review')).toBe('code-review');

    expect(
      formatSegmentDisplayLabel({
        type: 'bot_mention',
        bot_id: 'dev-lead',
        handle: 'dev-lead',
      }),
    ).toBe('dev-lead');
    expect(
      formatSegmentDisplayLabel({
        type: 'file_mention',
        path: 'src/foo.ts',
        label: '@src/foo.ts',
      }),
    ).toBe('src/foo.ts');
    expect(
      formatSegmentDisplayLabel({
        type: 'chat_mention',
        session_id: 's1',
        bot_id: 'dev-lead',
        title: '#权限审查',
      }),
    ).toBe('权限审查');
    expect(
      formatSegmentDisplayLabel({
        type: 'slash_command',
        command: '/compact',
        source: 'builtin',
      }),
    ).toBe('compact');
    expect(
      formatSegmentDisplayLabel({
        type: 'skill_ref',
        skill_id: 'code-review',
        name: 'code-review',
        source: 'project',
      }),
    ).toBe('code-review');

    // segmentToTokenAttrs 产出无符号展示 label，同时在 command 字段保留 `/plan` 协议值。
    const cmdAttrs = segmentToTokenAttrs({
      type: 'slash_command',
      command: '/plan',
      source: 'builtin',
    });
    expect(cmdAttrs.label).toBe('plan');
    expect(cmdAttrs.command).toBe('/plan');
    expect(
      formatTokenDisplayLabel('bot_mention', {
        id: 'dev-lead',
        label: '@dev-lead',
        handle: '@dev-lead',
      }),
    ).toBe('dev-lead');
  });

  it('detects @, $, and / triggers after start, whitespace, or adjacent atomic chip only', () => {
    expect(findComposerTriTrigger('@dev', 1)).toEqual({
      kind: 'mention',
      from: 1,
      to: 5,
      query: 'dev',
    });
    expect(findComposerTriTrigger('Ask \uFFFC$code', 1)).toEqual({
      kind: 'skill',
      from: 6,
      to: 11,
      query: 'code',
    });
    expect(findComposerTriTrigger('hello /skill:rev', 1)).toEqual({
      kind: 'slash',
      from: 7,
      to: 17,
      query: 'skill:rev',
    });

    // 邮箱、URL 与普通价格文本不应误触发。
    expect(findComposerTriTrigger('user@example.com', 1)).toBeNull();
    expect(findComposerTriTrigger('https://example.com/path', 1)).toBeNull();
    expect(findComposerTriTrigger('cost$50', 1)).toBeNull();
  });

  it('hydrates provider-specific slash commands and retains /skill: mirrors', () => {
    const claudeCmds = buildProviderSlashCommands(
      'claude',
      DEFAULT_COMPOSER_SKILLS,
    );
    const agyCmds = buildProviderSlashCommands('agy', DEFAULT_COMPOSER_SKILLS);

    expect(claudeCmds.some((c) => c.command === '/security-review')).toBe(true);
    expect(claudeCmds.some((c) => c.command === '/goal')).toBe(false);
    expect(agyCmds.some((c) => c.command === '/goal')).toBe(true);
    expect(agyCmds.some((c) => c.command === '/security-review')).toBe(false);
    expect(
      claudeCmds.some(
        (c) =>
          c.command === '/skill:code-review' && c.source === 'skill_mirror',
      ),
    ).toBe(true);
  });

  it('supports @bot > Chats drill-down without losing chats when query matches bot prefix', () => {
    const backend = new FakeBackend();
    const chatsByBot = new Map<string, readonly ComposerChatRef[]>([
      [
        'dev-lead',
        [
          {
            sessionId: 's-acl',
            botId: 'dev-lead',
            title: 'AgentCatalog 权限审查',
            branch: 'refactor/acl',
          },
        ],
      ],
    ]);

    const items = buildTriSuggestItems({
      kind: 'mention',
      query: 'dev',
      engine: 'claude',
      bots: backend.workbench.bots,
      files: backend.workbench.files,
      skills: DEFAULT_COMPOSER_SKILLS,
      chatsByBot,
      drillBotId: 'dev-lead',
    });

    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      kind: 'chat',
      chat: { sessionId: 's-acl', title: 'AgentCatalog 权限审查' },
    });
  });

  it('maps 4-level permission enum cleanly', () => {
    expect(normalizePermissionMode('ask')).toBe('ask');
    expect(normalizePermissionMode('default')).toBe('accept_edits');
    expect(normalizePermissionMode('accept_edits')).toBe('accept_edits');
    expect(normalizePermissionMode('smart_auto')).toBe('smart_auto');
    expect(normalizePermissionMode('turbo')).toBe('full_access');
    expect(normalizePermissionMode('full_access')).toBe('full_access');

    expect(toSessionMetaPermission('ask')).toBe('ask');
    expect(toSessionMetaPermission('accept_edits')).toBe('default');
    expect(toSessionMetaPermission('smart_auto')).toBe('default');
    expect(toSessionMetaPermission('full_access')).toBe('turbo');
  });

  it('computes exact integer 7-row context stats and never resets to 0 while streaming', () => {
    const idle = computeExactContextStats({
      ctxTokens: 69.2,
      ctxPrevTokens: 61.5,
      running: false,
      exact: {
        maxTokens: 1_000_000,
        totalTokens: 69_200,
        prevTotalTokens: 61_500,
        systemPromptTokens: 12_400,
        systemToolsTokens: 31_200,
        skillsTokens: 5_100,
        memoryFilesTokens: 1_500,
        messagesTokens: 19_000,
        autocompactBufferTokens: 33_000,
        freeSpaceTokens: 897_800,
      },
    });
    expect(idle.rows.map((r) => r.key)).toEqual([
      'ctx.prompt',
      'ctx.tools',
      'ctx.skills',
      'ctx.memory',
      'ctx.msgs',
      'ctx.buffer',
      'ctx.free',
    ]);
    expect(idle.rows[0]?.tokens).toBe(12_400);
    expect(formatExactTokens(idle.rows[4]?.tokens ?? 0)).toBe('19,000');

    // 流式阶段即使后端瞬间上报 0，仍保留上一次非零快照，绝不归零。
    const streamingZero = computeExactContextStats({
      ctxTokens: 0,
      ctxPrevTokens: 0,
      running: true,
      lastNonZeroTokens: 69_200,
    });
    expect(streamingZero.totalTokens).toBe(69_200);
  });

  it('resolves model capability schemas and normalizes unsupported effort levels', () => {
    const agyModel = resolveModelCapability(
      DEFAULT_HARNESS_CAPABILITIES,
      'agy',
      'Gemini 4 Hydrogen',
    );
    expect(agyModel?.ultracode).toBe(false);
    expect(agyModel?.effort_levels).toEqual(['low', 'medium', 'high', 'xhigh']);
    expect(normalizeEffortForCapability('max', agyModel)).toBe('xhigh');

    const claudeUnavailable = resolveModelCapability(
      DEFAULT_HARNESS_CAPABILITIES,
      'claude',
      'Claude Fable 5.1',
    );
    expect(claudeUnavailable?.available).toBe(false);
    expect(claudeUnavailable?.fallback_model).toBe('Claude Sonnet 5.5');
    expect(defaultEffortForModel(agyModel)).toBe('medium');
  });

  it('parses pasted plain text tokens into atomic segments while rejecting emails, URLs, currency, hex colors, headings, and plain paths', () => {
    const backend = new FakeBackend();
    const chatsByBot = new Map<string, readonly ComposerChatRef[]>([
      [
        'dev-lead',
        [
          {
            sessionId: 's-acl',
            botId: 'dev-lead',
            title: 'AgentCatalog 权限审查',
          },
        ],
      ],
    ]);

    const parsed = parsePlainTextToSegments(
      'Ask @dev-lead check @src/foo/bar.ts and @README.md with $code-review /compact /rewind /skill:pr-summary #AgentCatalog 权限审查 #sprint-review\nEmail alice@example.com visit https://example.com/a/b pay $100 or $12.50 path a/b/c /usr/local/bin env $HOME color #fff #1a2b3c issue #41\n# Heading Title',
      {
        bots: backend.workbench.bots,
        files: backend.workbench.files,
        skills: DEFAULT_COMPOSER_SKILLS,
        chatsByBot,
        engine: 'claude',
      },
    );

    const tokenTypes = parsed
      .filter((seg) => seg.type !== 'text')
      .map((seg) =>
        seg.type === 'bot_mention'
          ? `bot:${seg.bot_id}`
          : seg.type === 'file_mention'
            ? `file:${seg.path}`
            : seg.type === 'skill_ref'
              ? `skill:${seg.name}`
              : seg.type === 'slash_command'
                ? `cmd:${seg.command}`
                : `chat:${seg.title}`,
      );

    expect(tokenTypes).toEqual([
      'bot:dev-lead',
      'file:src/foo/bar.ts',
      'file:README.md',
      'skill:code-review',
      'cmd:/compact',
      'cmd:/rewind',
      'skill:pr-summary',
      'chat:AgentCatalog 权限审查',
      'chat:sprint-review',
    ]);

    // 确认所有反例均原样保留在 text 片段中，零误伤
    const combinedText = parsed
      .filter((seg) => seg.type === 'text')
      .map((seg) => seg.text)
      .join('');
    expect(combinedText).toContain('alice@example.com');
    expect(combinedText).toContain('https://example.com/a/b');
    expect(combinedText).toContain('$100');
    expect(combinedText).toContain('$12.50');
    expect(combinedText).toContain('a/b/c');
    expect(combinedText).toContain('/usr/local/bin');
    expect(combinedText).toContain('$HOME');
    expect(combinedText).toContain('#fff');
    expect(combinedText).toContain('#1a2b3c');
    expect(combinedText).toContain('#41');
    expect(combinedText).toContain('# Heading Title');
  });

  it('prevents token-text gluing in segmentsToPlainText and round-trips optional scoped bot_mention session fields', () => {
    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
        { type: 'text', text: '你好' },
      ]),
    ).toBe('@coder 你好');

    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
        { type: 'slash_command', command: '/compact', source: 'builtin' },
      ]),
    ).toBe('@coder /compact');

    // 已有空格或紧跟标点时不产生双空格
    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
        { type: 'text', text: ' 你好' },
      ]),
    ).toBe('@coder 你好');
    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
        { type: 'text', text: ', please' },
      ]),
    ).toBe('@coder, please');

    // 粘贴间距规整：相邻芯片与末尾芯片自动补单空格，无双空格
    const spaced = normalizePastedSegmentSpacing(
      [
        { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
        { type: 'slash_command', command: '/plan', source: 'builtin' },
      ],
      true,
    );
    expect(spaced).toEqual([
      { type: 'bot_mention', bot_id: 'coder', handle: 'coder' },
      { type: 'text', text: ' ' },
      { type: 'slash_command', command: '/plan', source: 'builtin' },
      { type: 'text', text: ' ' },
    ]);

    // 带可选 session_id / session_title 的精准 bot_mention 无损往返
    const scoped: ComposerSegment[] = [
      {
        type: 'bot_mention',
        bot_id: 'coder',
        handle: 'coder',
        session_id: 's-auth',
        session_title: 'wt-auth',
      },
      { type: 'text', text: ' 检查鉴权' },
    ];
    const doc = segmentsToTiptapContent(scoped);
    const roundTripped = serializeComposerJson(doc);
    expect(roundTripped.segments).toEqual(scoped);
    expect(roundTripped.mentionedBotIds).toEqual(['coder']);
    expect(roundTripped.plainText).toBe('@coder 检查鉴权');
  });
});
