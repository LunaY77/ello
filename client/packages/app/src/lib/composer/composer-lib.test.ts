import { describe, expect, it } from 'vitest';

import {
  buildHarnessCapabilityCatalog,
  buildProviderSlashCommands,
  buildTriSuggestItems,
  computeExactContextStats,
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
  skillDescriptorToComposerSkill,
  stripTokenTriggerPrefix,
  type ComposerChatRef,
  type ComposerSegment,
} from './index';

import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';

describe('composer library', () => {
  it('serializes ordered multi-@bot interleaved segments and round-trips losslessly', () => {
    const segments: ComposerSegment[] = [
      { type: 'text', text: 'Ask ' },
      { type: 'bot_mention', bot_id: 'reviewer', name: 'reviewer' },
      { type: 'text', text: ' to check ' },
      {
        type: 'file_mention',
        path: 'python/ello/agents/permissions.py',
        label: 'permissions.py',
      },
      { type: 'text', text: ' then ' },
      { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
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
        name: 'dev-lead',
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

  it('detects @ and / triggers after start, whitespace, or adjacent atomic chip only (zero $ trigger)', () => {
    expect(findComposerTriTrigger('@dev', 1)).toEqual({
      kind: 'mention',
      from: 1,
      to: 5,
      query: 'dev',
    });
    // C15: 彻底移除 `$` 触发器
    expect(findComposerTriTrigger('Ask \uFFFC$code', 1)).toBeNull();
    expect(findComposerTriTrigger('$review', 1)).toBeNull();
    expect(findComposerTriTrigger('/plan', 1, false)).toEqual({
      kind: 'slash',
      from: 1,
      to: 6,
      query: 'plan',
      isDocumentStart: true,
    });
    expect(findComposerTriTrigger('hello /skill:rev', 1, false)).toEqual({
      kind: 'slash',
      from: 7,
      to: 17,
      query: 'skill:rev',
      isDocumentStart: false,
    });
    // 第 2 行行首 `/` 视为非文档首
    expect(findComposerTriTrigger('/rev', 10, true)).toEqual({
      kind: 'slash',
      from: 10,
      to: 14,
      query: 'rev',
      isDocumentStart: false,
    });

    // 邮箱、URL、路径（含第二个 `/`）与普通价格文本不应误触发。
    expect(findComposerTriTrigger('user@example.com', 1)).toBeNull();
    expect(findComposerTriTrigger('https://example.com/path', 1)).toBeNull();
    expect(findComposerTriTrigger('/Users/foo/bar', 1)).toBeNull();
    expect(findComposerTriTrigger('cost$50', 1)).toBeNull();
  });

  it('hydrates provider-specific slash commands and retains /skill: mirrors', () => {
    const backend = new FakeBackend();
    const skills = backend.skills.map(skillDescriptorToComposerSkill);
    const claudeCmds = buildProviderSlashCommands('claude', skills, [
      {
        name: '/security-review',
        description: 'Run security audit',
        source: 'provider',
      },
    ]);
    const agyCmds = buildProviderSlashCommands('agy', skills, [
      {
        name: '/goal',
        description: 'Run autonomous goal mode',
        source: 'provider',
      },
    ]);

    expect(claudeCmds.some((c) => c.command === '/security-review')).toBe(true);
    expect(agyCmds.some((c) => c.command === '/goal')).toBe(true);
    expect(
      claudeCmds.some(
        (c) => c.command.startsWith('/skill:') && c.source === 'skill_mirror',
      ),
    ).toBe(true);
  });

  it('supports @bot > Chats drill-down without losing chats when query matches bot prefix', () => {
    const backend = new FakeBackend();
    const skills = backend.skills.map(skillDescriptorToComposerSkill);
    const chatsByBot = new Map<string, readonly ComposerChatRef[]>([
      [
        SEED_BOT_IDS.devLead,
        [
          {
            sessionId: 's-acl',
            botId: SEED_BOT_IDS.devLead,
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
      bots: backend.bots,
      filePaths: Object.keys(backend.files),
      skills,
      chatsByBot,
      drillBotId: SEED_BOT_IDS.devLead,
    });

    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      kind: 'chat',
      chat: { sessionId: 's-acl', title: 'AgentCatalog 权限审查' },
    });
  });

  it('maps 4-level permission enum cleanly', () => {
    expect(normalizePermissionMode('ask')).toBe('ask');
    expect(normalizePermissionMode('accept_edits')).toBe('accept_edits');
    expect(normalizePermissionMode('smart_auto')).toBe('smart_auto');
    expect(normalizePermissionMode('full_access')).toBe('full_access');
    expect(normalizePermissionMode(null)).toBe('accept_edits');
  });

  it('computes exact integer 7-row context stats and never resets to 0 while streaming', () => {
    const idle = computeExactContextStats({
      tokens: 69_200,
      prevTokens: 61_500,
      window: 1_000_000,
      running: false,
      breakdown: {
        precision: 'exact',
        system_prompt: 12_400,
        system_tools: 31_200,
        skills: 5_100,
        memory_files: 1_500,
        messages: 19_000,
        autocompact_buffer: 33_000,
        free_space: 897_800,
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
      tokens: 0,
      prevTokens: 0,
      running: true,
      lastNonZeroTokens: 69_200,
    });
    expect(streamingZero.totalTokens).toBe(69_200);
  });

  it('resolves model capability schemas from dynamic harnesses and normalizes unsupported effort levels', () => {
    const backend = new FakeBackend();
    const catalog = buildHarnessCapabilityCatalog(backend.harnesses);
    const agyModel = resolveModelCapability(
      catalog,
      'agy',
      'Gemini 4 Hydrogen',
    );
    expect(agyModel?.ultracode).toBe(false);
    expect(agyModel?.effort_levels).toContain('xhigh');
    expect(normalizeEffortForCapability('max', agyModel)).toBe('xhigh');
    expect(defaultEffortForModel(agyModel)).toBe('medium');

    // 未命中静态/探测目录的自定义模型必须保留原值透传，绝不静默回退为 models[0]
    const customModel = resolveModelCapability(
      catalog,
      'native',
      'zai/glm-5.4[1m]',
    );
    expect(customModel).not.toBeNull();
    expect(customModel?.id).toBe('zai/glm-5.4[1m]');
    expect(customModel?.name).toBe('zai/glm-5.4[1m]');
    expect(customModel?.harness).toBe('native');
    expect(customModel?.available).toBe(true);
    expect(resolveModelCapability(catalog, 'native', '   ')).toBeNull();
  });

  it('parses pasted plain text tokens into atomic segments while rejecting emails, URLs, currency, hex colors, headings, and plain paths', () => {
    const backend = new FakeBackend();
    const skills = backend.skills.map(skillDescriptorToComposerSkill);
    const chatsByBot = new Map<string, readonly ComposerChatRef[]>([
      [
        SEED_BOT_IDS.devLead,
        [
          {
            sessionId: 's-acl',
            botId: SEED_BOT_IDS.devLead,
            title: 'AgentCatalog 权限审查',
          },
        ],
      ],
    ]);

    const parsed = parsePlainTextToSegments(
      'Ask @dev-lead check @src/foo/bar.ts and @README.md with $code-review /compact /rewind /skill:pr-summary #AgentCatalog 权限审查 #sprint-review\nEmail alice@example.com visit https://example.com/a/b pay $100 or $12.50 path a/b/c /usr/local/bin env $HOME color #fff #1a2b3c issue #41\n# Heading Title',
      {
        bots: backend.bots,
        filePaths: Object.keys(backend.files),
        skills,
        chatsByBot,
        engine: 'claude',
      },
    );

    const tokenTypes = parsed
      .filter((seg) => seg.type !== 'text')
      .map((seg) =>
        seg.type === 'bot_mention'
          ? `bot:${seg.name}`
          : seg.type === 'file_mention'
            ? `file:${seg.path}`
            : seg.type === 'skill_ref'
              ? `skill:${seg.name}`
              : seg.type === 'slash_command'
                ? `cmd:${seg.command}`
                : seg.type === 'image_ref'
                  ? `image:${seg.attachment_id}`
                  : `chat:${seg.title}`,
      );

    expect(tokenTypes).toEqual([
      'bot:dev-lead',
      'file:src/foo/bar.ts',
      'file:README.md',
      'cmd:/compact',
      'cmd:/rewind',
      'skill:pr-summary',
      'chat:AgentCatalog 权限审查',
      'chat:sprint-review',
    ]);

    // 确认所有反例及 `$code-review` 均原样保留在 text 片段中，零误伤
    const combinedText = parsed
      .filter((seg) => seg.type === 'text')
      .map((seg) => seg.text)
      .join('');
    expect(combinedText).toContain('$code-review');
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
        { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
        { type: 'text', text: '你好' },
      ]),
    ).toBe('@coder 你好');

    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
        { type: 'slash_command', command: '/compact', source: 'builtin' },
      ]),
    ).toBe('@coder /compact');

    // 已有空格或紧跟标点时不产生双空格
    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
        { type: 'text', text: ' 你好' },
      ]),
    ).toBe('@coder 你好');
    expect(
      segmentsToPlainText([
        { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
        { type: 'text', text: ', please' },
      ]),
    ).toBe('@coder, please');

    // 粘贴间距规整：相邻芯片与末尾芯片自动补单空格，无双空格
    const spaced = normalizePastedSegmentSpacing(
      [
        { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
        { type: 'slash_command', command: '/plan', source: 'builtin' },
      ],
      true,
    );
    expect(spaced).toEqual([
      { type: 'bot_mention', bot_id: 'coder', name: 'coder' },
      { type: 'text', text: ' ' },
      { type: 'slash_command', command: '/plan', source: 'builtin' },
      { type: 'text', text: ' ' },
    ]);

    // 带可选 session_id / session_title 的精准 bot_mention 无损往返
    const scoped: ComposerSegment[] = [
      {
        type: 'bot_mention',
        bot_id: 'coder',
        name: 'coder',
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

  it('triggers @ mention for Unicode Chinese names and multi-word active bot names', () => {
    expect(
      findComposerTriTrigger('请 @架构师', 1, false, ['代码架构师']),
    ).toEqual({
      kind: 'mention',
      from: 3,
      to: 7,
      query: '架构师',
    });

    expect(
      findComposerTriTrigger('请 @Code Rev', 1, false, ['Code Reviewer']),
    ).toEqual({
      kind: 'mention',
      from: 3,
      to: 12,
      query: 'Code Rev',
    });

    // 普通句内空格不匹配任何带空格 Bot 名称时自动收起弹窗
    expect(
      findComposerTriTrigger('请 @coder 继续', 1, false, ['coder']),
    ).toBeNull();
  });
});
