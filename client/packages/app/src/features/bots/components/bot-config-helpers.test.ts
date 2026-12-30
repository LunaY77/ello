import { describe, expect, it } from 'vitest';

import {
  countDocumentLines,
  extractMarkdownToc,
  filterAndGroupHarnesses,
  filterAndGroupModels,
  filterMemoryFacts,
  filterProjectMemories,
  filterSkills,
  filterSupportedConnectors,
  filterTopicNotes,
  forgetMemoryFactById,
  formatPureBotName,
  getModelsForHarness,
  getPrimaryPermissionSelection,
  groupBotSkills,
  hasMeaningfulFactDate,
  isImeComposingKeyEvent,
  normalizeEffortToStop,
  parseMarkdownDocument,
  parseMarkdownInline,
  resolveEffectiveEffortStop,
  restoreForgottenMemoryFact,
} from './bot-config-helpers';
import {
  STORY_CONNECTORS,
  STORY_HARNESSES,
  STORY_MEMORY_FACTS,
  STORY_MODELS,
  STORY_PROJECT_MEMORIES,
  STORY_SKILLS,
  STORY_SOUL_DOCUMENT,
  STORY_TOPIC_NOTES,
} from './bot-config-story-data';
import type { BotConfigConnectorItem } from './bot-config-types';

describe('bot-config-helpers (Node pure logic)', () => {
  it('strips leading @ prefixes cleanly for pure Bot display names', () => {
    expect(formatPureBotName('@主控')).toBe('主控');
    expect(formatPureBotName('@@@developer  ')).toBe('developer');
    expect(formatPureBotName('   ', '@lead')).toBe('lead');
    expect(formatPureBotName(null, 'reviewer')).toBe('reviewer');
  });

  it('guards CJK IME composition events on both nativeEvent.isComposing and keyCode 229', () => {
    expect(isImeComposingKeyEvent({ nativeEvent: { isComposing: true } })).toBe(
      true,
    );
    expect(isImeComposingKeyEvent({ nativeEvent: { keyCode: 229 } })).toBe(
      true,
    );
    expect(isImeComposingKeyEvent({ keyCode: 229 })).toBe(true);
    expect(
      isImeComposingKeyEvent({
        nativeEvent: { isComposing: false, keyCode: 13 },
      }),
    ).toBe(false);
  });

  it('groups 9 harnesses into installed & available with deterministic search and flat nav order', () => {
    const all = filterAndGroupHarnesses(STORY_HARNESSES, '');
    expect(all.totalCount).toBe(9);
    expect(all.readyCount).toBe(5);
    expect(all.installed.map((h) => h.id)).toEqual([
      'claude',
      'agy',
      'codex',
      'opencode',
      'native',
    ]);
    expect(all.available.map((h) => h.id)).toEqual([
      'gemini-cli',
      'cursor-cli',
      'cline',
      'aider',
    ]);
    expect(all.flat).toHaveLength(9);

    const searchCli = filterAndGroupHarnesses(STORY_HARNESSES, 'cli');
    expect(searchCli.installed).toHaveLength(0);
    expect(searchCli.available.map((h) => h.id)).toEqual([
      'gemini-cli',
      'cursor-cli',
      'cline',
    ]);

    const searchVersion = filterAndGroupHarnesses(STORY_HARNESSES, 'v2.1.4');
    expect(searchVersion.flat.map((h) => h.id)).toEqual(['claude']);
  });

  it('filters and groups 38 models with single primary checkmark placement and harness scoping', () => {
    expect(STORY_MODELS).toHaveLength(38);

    const grouped = filterAndGroupModels(STORY_MODELS, '', 'claude-opus-4-6');
    expect(grouped.totalMatches).toBe(38);
    expect(grouped.providerCount).toBe(6);
    expect(grouped.sections[0]?.labelKind).toBe('recent');
    expect(grouped.sections[0]?.items.map((m) => m.id)).toEqual([
      'claude-opus-4-6',
      'kimi-code-cn/k3.1-pro[1m]',
    ]);
    // 唯一主勾选位于首个出现位置（Recent 组索引 0），不会在 Anthropic 组重复打勾
    expect(grouped.primarySelectedFlatIndex).toBe(0);

    // 非空搜索时不展示 Recent 分组，避免重复项
    const kimiSearch = filterAndGroupModels(
      STORY_MODELS,
      'k3.1',
      'kimi-code-cn/k3.1-pro[1m]',
    );
    expect(kimiSearch.sections.every((s) => s.labelKind === 'provider')).toBe(
      true,
    );
    expect(kimiSearch.totalMatches).toBe(3);
    expect(kimiSearch.primarySelectedFlatIndex).toBe(0);

    // Harness 模型作用域过滤
    const codexModels = getModelsForHarness(STORY_MODELS, 'codex');
    expect(codexModels.every((m) => m.providerShort === 'OpenAI')).toBe(true);
    expect(codexModels.length).toBe(7);

    const agyModels = getModelsForHarness(STORY_MODELS, 'agy');
    expect(
      agyModels.every(
        (m) => m.providerShort === 'Google' || m.providerShort === 'Anthropic',
      ),
    ).toBe(true);
  });

  it('resolves effort stops cleanly and handles extended permission values', () => {
    expect(normalizeEffortToStop('minimal')).toBe('low');
    expect(normalizeEffortToStop('ultra')).toBe('xhigh');
    expect(resolveEffectiveEffortStop('xhigh', ['none', 'low', 'medium'])).toBe(
      'medium',
    );
    expect(resolveEffectiveEffortStop('high', ['low', 'medium', 'high'])).toBe(
      'high',
    );

    expect(getPrimaryPermissionSelection('ask')).toBe('ask');
    expect(getPrimaryPermissionSelection('accept_edits')).toBe('accept_edits');
    expect(getPrimaryPermissionSelection('full_access')).toBe('full_access');
    expect(getPrimaryPermissionSelection('inherit')).toBeNull();
    expect(getPrimaryPermissionSelection('smart_auto')).toBeNull();
  });

  it('enforces GitHub and Feishu as the only supported connectors', () => {
    const mixed = [
      ...STORY_CONNECTORS,
      {
        id: 'conn-unsupported-slack',
        kind: 'slack' as unknown as BotConfigConnectorItem['kind'],
        name: 'Slack',
        connectionState: 'connected' as const,
        transportSummary: 'Socket Mode',
        allowed: false,
      },
      {
        id: 'conn-unsupported-tg',
        kind: 'telegram' as unknown as BotConfigConnectorItem['kind'],
        name: 'Telegram',
        connectionState: 'disconnected' as const,
        transportSummary: 'Bot API',
        allowed: false,
      },
    ];
    const supported = filterSupportedConnectors(mixed);
    expect(supported.map((c) => c.kind)).toEqual(['github', 'feishu']);
  });

  it('filters skills by source segment and search query across name and slashCommand', () => {
    expect(filterSkills(STORY_SKILLS, 'all', '')).toHaveLength(14);
    expect(
      filterSkills(STORY_SKILLS, 'project', '').every(
        (s) => s.source === 'project',
      ),
    ).toBe(true);
    expect(
      filterSkills(STORY_SKILLS, 'personal', '').every(
        (s) => s.source === 'personal',
      ),
    ).toBe(true);
    expect(
      filterSkills(STORY_SKILLS, 'builtin', '').every(
        (s) => s.source === 'builtin',
      ),
    ).toBe(true);

    const slashMatches = filterSkills(STORY_SKILLS, 'all', '/verify');
    expect(slashMatches.map((s) => s.name)).toEqual([
      'verification-before-completion',
    ]);
  });

  it('parses SOUL.md (140+ lines) TOC, tables, checklists, code blocks, and inline spans', () => {
    const zhLines = countDocumentLines(STORY_SOUL_DOCUMENT.zh);
    const enLines = countDocumentLines(STORY_SOUL_DOCUMENT.en);
    expect(zhLines).toBeGreaterThanOrEqual(140);
    expect(enLines).toBeGreaterThanOrEqual(140);
    expect(countDocumentLines('')).toBe(0);

    // 校验团队角色名严格对齐标准 7 角色集合
    expect(STORY_SOUL_DOCUMENT.zh).not.toContain('backend-dev');
    expect(STORY_SOUL_DOCUMENT.zh).not.toContain('frontend-dev');
    expect(STORY_SOUL_DOCUMENT.en).not.toContain('backend-dev');
    expect(STORY_SOUL_DOCUMENT.en).not.toContain('frontend-dev');

    const tocZh = extractMarkdownToc(STORY_SOUL_DOCUMENT.zh, 'soul');
    const tocEn = extractMarkdownToc(STORY_SOUL_DOCUMENT.en, 'soul');
    expect(tocZh).toHaveLength(10);
    expect(tocEn).toHaveLength(10);
    expect(tocZh[0]?.id).toBe('soul-1');

    const parsed = parseMarkdownDocument(STORY_SOUL_DOCUMENT.zh, 'soul');
    expect(parsed.blocks.some((b) => b.kind === 'table')).toBe(true);
    expect(parsed.blocks.some((b) => b.kind === 'code')).toBe(true);
    expect(parsed.blocks.some((b) => b.kind === 'blockquote')).toBe(true);
    expect(
      parsed.blocks.some(
        (b) => b.kind === 'list' && b.items.some((i) => i.checked === true),
      ),
    ).toBe(true);

    const inline = parseMarkdownInline(
      'Use **CLI-Parity** with `ello-server` now',
    );
    expect(inline).toEqual([
      { kind: 'text', text: 'Use ' },
      { kind: 'strong', text: 'CLI-Parity' },
      { kind: 'text', text: ' with ' },
      { kind: 'code', text: 'ello-server' },
      { kind: 'text', text: ' now' },
    ]);
  });

  it('filters memory facts/notes/project docs and supports lossless forget + undo restore', () => {
    const pickEn = (
      v: string | { readonly zh: string; readonly en: string },
    ) => (typeof v === 'string' ? v : v.en);

    const matchedFacts = filterMemoryFacts(
      STORY_MEMORY_FACTS,
      'Feishu',
      pickEn,
    );
    expect(matchedFacts.length).toBeGreaterThanOrEqual(1);

    const matchedTopics = filterTopicNotes(
      STORY_TOPIC_NOTES,
      'architecture-decisions',
      pickEn,
    );
    expect(matchedTopics.map((n) => n.slug)).toEqual([
      'architecture-decisions.md',
    ]);

    const matchedProj = filterProjectMemories(
      STORY_PROJECT_MEMORIES,
      'API_CONTRACTS',
      pickEn,
    );
    expect(matchedProj.map((p) => p.slug)).toEqual(['API_CONTRACTS.md']);

    const { nextFacts, snapshot } = forgetMemoryFactById(
      STORY_MEMORY_FACTS,
      'm02',
    );
    expect(snapshot?.index).toBe(1);
    expect(nextFacts).toHaveLength(STORY_MEMORY_FACTS.length - 1);
    expect(nextFacts.some((f) => f.id === 'm02')).toBe(false);

    expect(snapshot).not.toBeNull();
    if (snapshot) {
      const restored = restoreForgottenMemoryFact(nextFacts, snapshot);
      expect(restored).toHaveLength(STORY_MEMORY_FACTS.length);
      expect(restored[1]?.id).toBe('m02');
      // 幂等防护：重复恢复同一快照不会产生重复项
      expect(restoreForgottenMemoryFact(restored, snapshot)).toHaveLength(
        STORY_MEMORY_FACTS.length,
      );
    }
  });

  it('preserves #### headings, #tag lines, and non-table pipe lines without silently dropping text', () => {
    const md = [
      '# Top',
      '#### Level 4 Heading',
      '##### Level 5 Heading',
      'Intro paragraph',
      '#release-tag #design-pass',
      '| standalone pipe text without separator',
      'trailing line',
      '',
      '| Col A | Col B |',
      '| :--- | :--- |',
      '| v1 | v2 |',
    ].join('\n');

    const parsed = parseMarkdownDocument(md, 'edge');
    expect(parsed.blocks).toEqual([
      {
        kind: 'heading',
        level: 1,
        title: 'Top',
        tokens: [{ kind: 'text', text: 'Top' }],
      },
      {
        kind: 'heading',
        level: 4,
        title: 'Level 4 Heading',
        tokens: [{ kind: 'text', text: 'Level 4 Heading' }],
      },
      {
        kind: 'heading',
        level: 5,
        title: 'Level 5 Heading',
        tokens: [{ kind: 'text', text: 'Level 5 Heading' }],
      },
      {
        kind: 'paragraph',
        tokens: [
          {
            kind: 'text',
            text: 'Intro paragraph #release-tag #design-pass | standalone pipe text without separator trailing line',
          },
        ],
      },
      {
        kind: 'table',
        headers: [
          [{ kind: 'text', text: 'Col A' }],
          [{ kind: 'text', text: 'Col B' }],
        ],
        rows: [
          [[{ kind: 'text', text: 'v1' }], [{ kind: 'text', text: 'v2' }]],
        ],
      },
    ]);
  });

  it('groups enabled skills separately from source-bucketed global skill library and detects empty MEMORY.md dates', () => {
    const grouped = groupBotSkills(STORY_SKILLS, '');
    expect(grouped.totalCount).toBe(STORY_SKILLS.length);
    expect(grouped.enabled.every((s) => s.enabled)).toBe(true);
    expect(
      grouped.libraryGroups.every((g) => g.items.every((s) => !s.enabled)),
    ).toBe(true);
    expect(grouped.libraryGroups.map((g) => g.id)).toEqual([
      'builtin',
      'workspace',
      'personal',
      'plugin',
    ]);

    const filtered = groupBotSkills(STORY_SKILLS, 'sharp-edges');
    expect(filtered.enabled).toHaveLength(0);
    expect(filtered.libraryGroups).toHaveLength(1);
    expect(filtered.libraryGroups[0]?.id).toBe('personal');

    expect(hasMeaningfulFactDate('2026-12-30')).toBe(true);
    expect(hasMeaningfulFactDate('')).toBe(false);
    expect(hasMeaningfulFactDate('   ')).toBe(false);
    expect(hasMeaningfulFactDate('—')).toBe(false);
    expect(hasMeaningfulFactDate('-')).toBe(false);
    expect(hasMeaningfulFactDate(null)).toBe(false);
  });
});
