import type {
  BotConfigConnectorItem,
  BotConfigEffortLevel,
  BotConfigEffortStop,
  BotConfigHarnessOption,
  BotConfigMemoryFact,
  BotConfigModelOption,
  BotConfigPermissionMode,
  BotConfigPrimaryPermissionMode,
  BotConfigProjectMemory,
  BotConfigSkillGroupId,
  BotConfigSkillItem,
  BotConfigSkillSource,
  BotConfigSkillSourceFilter,
  BotConfigTopicNote,
} from './bot-config-types';

import type { LocalizedText } from '@/lib/i18n';

/** 分组后的执行引擎列表结果（已安装就绪 / 其他可用引擎 + 键盘导航扁平序）。 */
export interface GroupedHarnessesResult {
  readonly installed: readonly BotConfigHarnessOption[];
  readonly available: readonly BotConfigHarnessOption[];
  readonly flat: readonly BotConfigHarnessOption[];
  readonly readyCount: number;
  readonly totalCount: number;
}

/** 单个模型分组（最近使用或按供应商归类）。 */
export interface GroupedModelSection {
  readonly key: string;
  readonly labelKind: 'recent' | 'provider';
  readonly providerLabel: string;
  readonly showProviderShort: boolean;
  readonly items: readonly BotConfigModelOption[];
}

/** 分组后的模型查询结果（含扁平导航序与唯一主勾选索引）。 */
export interface GroupedModelsResult {
  readonly sections: readonly GroupedModelSection[];
  readonly flat: readonly BotConfigModelOption[];
  readonly primarySelectedFlatIndex: number;
  readonly totalMatches: number;
  readonly providerCount: number;
}

/** `SOUL.md` 章节目录条目。 */
export interface MarkdownTocItem {
  readonly id: string;
  readonly level: 2 | 3;
  readonly title: string;
}

/** Markdown 行内语法节点（纯结构化 AST，零 HTML 字符串拼接）。 */
export type MarkdownInlineToken =
  | { readonly kind: 'text'; readonly text: string }
  | { readonly kind: 'strong'; readonly text: string }
  | { readonly kind: 'code'; readonly text: string };

/** Markdown 块级语法节点。 */
export type MarkdownBlockNode =
  | {
      readonly kind: 'heading';
      readonly level: 1 | 2 | 3 | 4 | 5 | 6;
      readonly id?: string;
      readonly title: string;
      readonly tokens: readonly MarkdownInlineToken[];
    }
  | {
      readonly kind: 'paragraph';
      readonly tokens: readonly MarkdownInlineToken[];
    }
  | {
      readonly kind: 'blockquote';
      readonly tokens: readonly MarkdownInlineToken[];
    }
  | {
      readonly kind: 'code';
      readonly language: string;
      readonly code: string;
    }
  | {
      readonly kind: 'list';
      readonly ordered: boolean;
      readonly items: readonly {
        readonly checked?: boolean;
        readonly tokens: readonly MarkdownInlineToken[];
      }[];
    }
  | {
      readonly kind: 'table';
      readonly headers: readonly (readonly MarkdownInlineToken[])[];
      readonly rows: readonly (readonly (readonly MarkdownInlineToken[])[])[];
    };

/** 解析后的 Markdown 文档结构。 */
export interface ParsedMarkdownDocument {
  readonly blocks: readonly MarkdownBlockNode[];
  readonly toc: readonly MarkdownTocItem[];
}

/** 遗忘记忆时的撤销快照。 */
export interface ForgottenFactSnapshot {
  readonly fact: BotConfigMemoryFact;
  readonly index: number;
}

/**
 * 统一清洗 Bot 显示名：自动剥离前导 `@` 符号与首尾空白，严格遵守全站「零 `@BotName`」红线。
 */
export function formatPureBotName(
  name: string | null | undefined,
  fallback = '',
): string {
  const cleaned = (name ?? '').trim().replace(/^@+/, '').trim();
  if (cleaned.length > 0) return cleaned;
  return fallback.trim().replace(/^@+/, '').trim();
}

/**
 * 守卫中文/日文/韩文输入法组合态按键事件，防止候选词回车或 Esc 误触发弹层选择与提交。
 */
export { isImeComposingKeyEvent } from '@/lib/keymap';

/** 统计多行文本精确行数（空字符串记为 0 行）。 */
export function countDocumentLines(content: string): number {
  if (content.length === 0) return 0;
  return content.split('\n').length;
}

/**
 * 对执行引擎执行实时模糊搜索并分为「已安装就绪」与「其他可用引擎」两组，
 * 同时产出与视觉顺序严格一致的扁平导航数组供 `↑↓` 键盘漫游使用。
 */
export function filterAndGroupHarnesses(
  harnesses: readonly BotConfigHarnessOption[],
  query: string,
): GroupedHarnessesResult {
  const q = query.trim().toLowerCase();
  const readyCount = harnesses.filter((h) => h.installed).length;
  const matched = q
    ? harnesses.filter(
        (h) =>
          h.name.toLowerCase().includes(q) ||
          h.id.toLowerCase().includes(q) ||
          (h.cliVersion?.toLowerCase().includes(q) ?? false),
      )
    : harnesses;

  const installed = matched.filter((h) => h.installed);
  const available = matched.filter((h) => !h.installed);
  const flat = [...installed, ...available];

  return {
    installed,
    available,
    flat,
    readyCount,
    totalCount: harnesses.length,
  };
}

/** 按当前执行引擎过滤可见模型目录（若模型未限定 `harnessIds` 则在对应主引擎下可见）。 */
export function getModelsForHarness(
  models: readonly BotConfigModelOption[],
  harnessId: string,
): readonly BotConfigModelOption[] {
  const explicitScoped = models.filter(
    (m) => m.harnessIds && m.harnessIds.length > 0,
  );
  if (explicitScoped.length > 0) {
    const matched = models.filter(
      (m) => !m.harnessIds || m.harnessIds.includes(harnessId),
    );
    if (matched.length > 0) return matched;
  }

  switch (harnessId) {
    case 'claude':
      return models;
    case 'codex': {
      const openai = models.filter((m) => m.providerShort === 'OpenAI');
      return openai.length > 0 ? openai : models;
    }
    case 'agy': {
      const agyPool = models.filter(
        (m) => m.providerShort === 'Google' || m.providerShort === 'Anthropic',
      );
      return agyPool.length > 0 ? agyPool : models;
    }
    case 'opencode': {
      const cnPool = models.filter((m) =>
        ['Kimi', 'Zhipu', 'DeepSeek', 'Qwen', 'MiniMax'].includes(
          m.providerShort,
        ),
      );
      return cnPool.length > 0 ? cnPool : models;
    }
    case 'native':
      return models.slice(0, 12);
    default:
      return models;
  }
}

/**
 * 对 38+ 模型目录执行搜索并按「最近使用（仅空搜索）+ 供应商」分组。
 * 保证同一模型仅在首个出现位置展示唯一主勾选标记（`primarySelectedFlatIndex`），消除重复勾选噪声。
 */
export function filterAndGroupModels(
  models: readonly BotConfigModelOption[],
  query: string,
  selectedModelId: string | null,
): GroupedModelsResult {
  const q = query.trim().toLowerCase();
  const providerSet = new Set(models.map((m) => m.provider));

  const matched = q
    ? models.filter(
        (m) =>
          m.id.toLowerCase().includes(q) ||
          (m.displayName?.toLowerCase().includes(q) ?? false) ||
          m.provider.toLowerCase().includes(q) ||
          m.providerShort.toLowerCase().includes(q) ||
          m.contextWindowLabel.toLowerCase().includes(q),
      )
    : models;

  const sections: GroupedModelSection[] = [];
  if (!q) {
    const recents = matched.filter((m) => m.recent);
    if (recents.length > 0) {
      sections.push({
        key: 'recent',
        labelKind: 'recent',
        providerLabel: '',
        showProviderShort: true,
        items: recents,
      });
    }
  }

  const byProvider = new Map<string, BotConfigModelOption[]>();
  for (const model of matched) {
    const bucket = byProvider.get(model.provider);
    if (bucket) {
      bucket.push(model);
    } else {
      byProvider.set(model.provider, [model]);
    }
  }

  for (const [providerLabel, items] of byProvider.entries()) {
    sections.push({
      key: `provider:${providerLabel}`,
      labelKind: 'provider',
      providerLabel,
      showProviderShort: false,
      items,
    });
  }

  const flat: BotConfigModelOption[] = [];
  let primarySelectedFlatIndex = -1;
  for (const section of sections) {
    for (const item of section.items) {
      const idx = flat.length;
      flat.push(item);
      if (
        primarySelectedFlatIndex === -1 &&
        selectedModelId !== null &&
        item.id === selectedModelId
      ) {
        primarySelectedFlatIndex = idx;
      }
    }
  }

  return {
    sections,
    flat,
    primarySelectedFlatIndex,
    totalMatches: matched.length,
    providerCount: providerSet.size,
  };
}

/** 将 OpenAPI 扩展推理档位映射为 5 档分段条刻度。 */
export function normalizeEffortToStop(
  effort: BotConfigEffortLevel,
): BotConfigEffortStop {
  switch (effort) {
    case 'none':
      return 'none';
    case 'minimal':
    case 'low':
      return 'low';
    case 'medium':
      return 'medium';
    case 'high':
      return 'high';
    case 'xhigh':
    case 'max':
    case 'ultra':
      return 'xhigh';
  }
}

/** 切换模型时保证所选推理深度仍在目标模型支持范围内，否则回退至最高可用档。 */
export function resolveEffectiveEffortStop(
  current: BotConfigEffortLevel,
  supported: readonly BotConfigEffortStop[],
): BotConfigEffortStop {
  const stop = normalizeEffortToStop(current);
  if (supported.length === 0) return stop;
  if (supported.includes(stop)) return stop;
  return supported[supported.length - 1] ?? 'medium';
}

/** 将权限模式归一化为 3 档单选块状态（对扩展枚举 `inherit` / `smart_auto` 返回 `null` 以便无损展示）。 */
export function getPrimaryPermissionSelection(
  mode: BotConfigPermissionMode,
): BotConfigPrimaryPermissionMode | null {
  if (mode === 'ask' || mode === 'accept_edits' || mode === 'full_access') {
    return mode;
  }
  return null;
}

/**
 * 严格过滤受支持的连接器列表（Owner 硬约束：仅保留 `github` 与 `feishu`），
 * 仅保留 `GitHub` 与 `飞书 (Feishu)` 两类受支持连接器。
 */
export function filterSupportedConnectors(
  connectors: readonly BotConfigConnectorItem[],
): readonly BotConfigConnectorItem[] {
  return connectors.filter((item) => {
    const kind: string = item.kind;
    return kind === 'github' || kind === 'feishu';
  });
}

/** 技能库按来源分组结果。 */
export interface GroupedSkillLibraryBucket {
  readonly id: BotConfigSkillGroupId;
  readonly items: readonly BotConfigSkillItem[];
}

/** 技能列表双区结构：已启用置顶展开 + 全局可用技能库按来源分组。 */
export interface GroupedSkillsResult {
  readonly enabled: readonly BotConfigSkillItem[];
  readonly libraryGroups: readonly GroupedSkillLibraryBucket[];
  readonly totalEnabledCount: number;
  readonly totalLibraryCount: number;
  readonly totalCount: number;
  readonly matchedCount: number;
}

const SKILL_GROUP_ORDER: readonly BotConfigSkillGroupId[] = [
  'builtin',
  'workspace',
  'personal',
  'plugin',
  'bot',
];

function mapSkillSourceToGroupId(
  source: BotConfigSkillSource,
): BotConfigSkillGroupId {
  switch (source) {
    case 'project':
      return 'workspace';
    case 'personal':
      return 'personal';
    case 'plugin':
      return 'plugin';
    case 'bot':
      return 'bot';
    default:
      return 'builtin';
  }
}

/**
 * 将技能列表按「已启用技能（置顶）」与「全局可用技能库（按官方内建 / 工作区 / 个人分组）」拆分并执行实时搜索过滤。
 */
export function groupBotSkills(
  skills: readonly BotConfigSkillItem[],
  query: string,
): GroupedSkillsResult {
  const q = query.trim().toLowerCase();
  const totalEnabledCount = skills.filter((s) => s.enabled).length;
  const matched = q
    ? skills.filter(
        (skill) =>
          skill.name.toLowerCase().includes(q) ||
          skill.slashCommand.toLowerCase().includes(q),
      )
    : skills;

  const enabled: BotConfigSkillItem[] = [];
  const buckets = new Map<BotConfigSkillGroupId, BotConfigSkillItem[]>();

  for (const skill of matched) {
    if (skill.enabled) {
      enabled.push(skill);
      continue;
    }
    const groupId = mapSkillSourceToGroupId(skill.source);
    const list = buckets.get(groupId);
    if (list) {
      list.push(skill);
    } else {
      buckets.set(groupId, [skill]);
    }
  }

  const libraryGroups: GroupedSkillLibraryBucket[] = [];
  for (const groupId of SKILL_GROUP_ORDER) {
    const items = buckets.get(groupId);
    if (items && items.length > 0) {
      libraryGroups.push({ id: groupId, items });
    }
  }

  return {
    enabled,
    libraryGroups,
    totalEnabledCount,
    totalLibraryCount: skills.length - totalEnabledCount,
    totalCount: skills.length,
    matchedCount: matched.length,
  };
}

/** 判断 `MEMORY.md` 事实条目是否具有真实有效日期前缀（排除空串、短横与占位破折号）。 */
export function hasMeaningfulFactDate(
  date: string | null | undefined,
): boolean {
  const trimmed = (date ?? '').trim();
  return trimmed !== '' && trimmed !== '—' && trimmed !== '-';
}

/** 按来源分段与关键字实时过滤装配技能。 */
export function filterSkills(
  skills: readonly BotConfigSkillItem[],
  sourceFilter: BotConfigSkillSourceFilter,
  query: string,
): readonly BotConfigSkillItem[] {
  const q = query.trim().toLowerCase();
  return skills.filter((skill) => {
    const matchSource = sourceFilter === 'all' || skill.source === sourceFilter;
    const matchQuery =
      !q ||
      skill.name.toLowerCase().includes(q) ||
      skill.slashCommand.toLowerCase().includes(q);
    return matchSource && matchQuery;
  });
}

/** 过滤 `MEMORY.md` 事实索引条目。 */
export function filterMemoryFacts(
  facts: readonly BotConfigMemoryFact[],
  query: string,
  pickTextFn: (value: string | LocalizedText) => string,
): readonly BotConfigMemoryFact[] {
  const q = query.trim().toLowerCase();
  if (!q) return facts;
  return facts.filter((fact) => {
    const text = pickTextFn(fact.text).toLowerCase();
    const source = pickTextFn(fact.source).toLowerCase();
    return text.includes(q) || source.includes(q) || fact.date.includes(q);
  });
}

/** 过滤 `memory/*.md` 主题笔记。 */
export function filterTopicNotes(
  notes: readonly BotConfigTopicNote[],
  query: string,
  pickTextFn: (value: string | LocalizedText) => string,
): readonly BotConfigTopicNote[] {
  const q = query.trim().toLowerCase();
  if (!q) return notes;
  return notes.filter((note) => {
    const content = pickTextFn(note.content).toLowerCase();
    const cat = pickTextFn(note.category).toLowerCase();
    return (
      note.slug.toLowerCase().includes(q) ||
      content.includes(q) ||
      cat.includes(q)
    );
  });
}

/** 过滤项目共享记忆文档。 */
export function filterProjectMemories(
  docs: readonly BotConfigProjectMemory[],
  query: string,
  pickTextFn: (value: string | LocalizedText) => string,
): readonly BotConfigProjectMemory[] {
  const q = query.trim().toLowerCase();
  if (!q) return docs;
  return docs.filter((doc) => {
    const content = pickTextFn(doc.content).toLowerCase();
    return (
      doc.slug.toLowerCase().includes(q) ||
      doc.project.toLowerCase().includes(q) ||
      content.includes(q)
    );
  });
}

/** 不可变地遗忘指定 ID 事实并返回可供撤销恢复的快照。 */
export function forgetMemoryFactById(
  facts: readonly BotConfigMemoryFact[],
  factId: string,
): {
  readonly nextFacts: readonly BotConfigMemoryFact[];
  readonly snapshot: ForgottenFactSnapshot | null;
} {
  const index = facts.findIndex((item) => item.id === factId);
  if (index < 0) return { nextFacts: facts, snapshot: null };
  const removed = facts[index];
  if (!removed) return { nextFacts: facts, snapshot: null };
  return {
    nextFacts: [...facts.slice(0, index), ...facts.slice(index + 1)],
    snapshot: { fact: removed, index },
  };
}

/** 将遗忘快照还原回原位置（若已存在同 ID 则跳过防重复）。 */
export function restoreForgottenMemoryFact(
  facts: readonly BotConfigMemoryFact[],
  snapshot: ForgottenFactSnapshot,
): readonly BotConfigMemoryFact[] {
  if (facts.some((item) => item.id === snapshot.fact.id)) {
    return facts;
  }
  const safeIdx = Math.max(0, Math.min(snapshot.index, facts.length));
  return [...facts.slice(0, safeIdx), snapshot.fact, ...facts.slice(safeIdx)];
}

/**
 * 解析单行 Markdown 内联强调（`**text**`）与行内代码（`` `code` ``），
 * 返回纯文本 token 数组供 React 安全渲染（彻底杜绝 `dangerouslySetInnerHTML`）。
 */
export function parseMarkdownInline(
  raw: string,
): readonly MarkdownInlineToken[] {
  const tokens: MarkdownInlineToken[] = [];
  const pattern = /`([^`]+)`|\*\*([^*]+)\*\*/g;
  let lastIdx = 0;
  let match: RegExpExecArray | null = pattern.exec(raw);

  while (match !== null) {
    if (match.index > lastIdx) {
      tokens.push({ kind: 'text', text: raw.slice(lastIdx, match.index) });
    }
    if (match[1] !== undefined) {
      tokens.push({ kind: 'code', text: match[1] });
    } else if (match[2] !== undefined) {
      tokens.push({ kind: 'strong', text: match[2] });
    }
    lastIdx = match.index + match[0].length;
    match = pattern.exec(raw);
  }

  if (lastIdx < raw.length) {
    tokens.push({ kind: 'text', text: raw.slice(lastIdx) });
  }
  return tokens;
}

function splitMarkdownTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, '').replace(/\|$/, '');
  return trimmed.split('|').map((cell) => cell.trim());
}

const HEADING_LINE_RE = /^(#{1,6})\s+(.*)$/;
const TABLE_SEPARATOR_RE = /^\|?\s*:?-{2,}/;

function isMarkdownTableStart(
  lines: readonly string[],
  index: number,
): boolean {
  const cur = (lines[index] ?? '').trim();
  const next = (lines[index + 1] ?? '').trim();
  return cur.startsWith('|') && TABLE_SEPARATOR_RE.test(next);
}

/**
 * 轻量确定性 Markdown 解析器：支持 H1–H6（H2 自动生成稳定章节锚点 ID）、引用块、
 * 有序/无序/任务清单、表格与围栏代码块；对 `#tag` 与非表格 `|` 普通文本无损保留为段落。
 */
export function parseMarkdownDocument(
  content: string,
  anchorPrefix = 'doc-sec',
): ParsedMarkdownDocument {
  const lines = content.split('\n');
  const blocks: MarkdownBlockNode[] = [];
  const toc: MarkdownTocItem[] = [];
  let i = 0;
  let headingSeq = 0;

  while (i < lines.length) {
    const line = lines[i] ?? '';
    const trimmed = line.trim();

    if (trimmed === '') {
      i += 1;
      continue;
    }

    // Fenced code block
    if (trimmed.startsWith('```')) {
      const language = trimmed.slice(3).trim();
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !(lines[i] ?? '').trim().startsWith('```')) {
        codeLines.push(lines[i] ?? '');
        i += 1;
      }
      if (i < lines.length) i += 1;
      blocks.push({
        kind: 'code',
        language,
        code: codeLines.join('\n'),
      });
      continue;
    }

    // Headings (# .. ###### + 空白)
    const headingMatch = trimmed.match(HEADING_LINE_RE);
    if (headingMatch && headingMatch[1] && headingMatch[2] !== undefined) {
      const level = headingMatch[1].length as 1 | 2 | 3 | 4 | 5 | 6;
      const title = headingMatch[2].trim();
      if (level === 2) {
        headingSeq += 1;
        const id = `${anchorPrefix}-${headingSeq}`;
        toc.push({ id, level: 2, title });
        blocks.push({
          kind: 'heading',
          level,
          id,
          title,
          tokens: parseMarkdownInline(title),
        });
      } else {
        blocks.push({
          kind: 'heading',
          level,
          title,
          tokens: parseMarkdownInline(title),
        });
      }
      i += 1;
      continue;
    }

    // Blockquote
    if (trimmed.startsWith('> ')) {
      const quoteLines: string[] = [];
      while (i < lines.length && (lines[i] ?? '').trim().startsWith('> ')) {
        quoteLines.push((lines[i] ?? '').trim().slice(2));
        i += 1;
      }
      blocks.push({
        kind: 'blockquote',
        tokens: parseMarkdownInline(quoteLines.join(' ')),
      });
      continue;
    }

    // Pipe Table（仅当下一行为合法分隔线时按表格解析，否则按普通段落保留）
    if (isMarkdownTableStart(lines, i)) {
      const headers = splitMarkdownTableRow(trimmed).map(parseMarkdownInline);
      i += 2;
      const rows: (readonly (readonly MarkdownInlineToken[])[])[] = [];
      while (i < lines.length && (lines[i] ?? '').trim().startsWith('|')) {
        rows.push(
          splitMarkdownTableRow(lines[i] ?? '').map(parseMarkdownInline),
        );
        i += 1;
      }
      blocks.push({ kind: 'table', headers, rows });
      continue;
    }

    // Unordered or checklist items
    if (/^[-*]\s+/.test(trimmed)) {
      const items: {
        readonly checked?: boolean;
        readonly tokens: readonly MarkdownInlineToken[];
      }[] = [];
      while (i < lines.length && /^[-*]\s+/.test((lines[i] ?? '').trim())) {
        const rawItem = (lines[i] ?? '').trim().replace(/^[-*]\s+/, '');
        const checkMatch = rawItem.match(/^\[(x|X| )\]\s+(.*)$/);
        if (checkMatch && checkMatch[2] !== undefined) {
          items.push({
            checked: checkMatch[1]?.toLowerCase() === 'x',
            tokens: parseMarkdownInline(checkMatch[2]),
          });
        } else {
          items.push({ tokens: parseMarkdownInline(rawItem) });
        }
        i += 1;
      }
      blocks.push({ kind: 'list', ordered: false, items });
      continue;
    }

    // Ordered list
    if (/^\d+\.\s+/.test(trimmed)) {
      const items: { readonly tokens: readonly MarkdownInlineToken[] }[] = [];
      while (i < lines.length && /^\d+\.\s+/.test((lines[i] ?? '').trim())) {
        const rawItem = (lines[i] ?? '').trim().replace(/^\d+\.\s+/, '');
        items.push({ tokens: parseMarkdownInline(rawItem) });
        i += 1;
      }
      blocks.push({ kind: 'list', ordered: true, items });
      continue;
    }

    // Paragraph (仅在合法块级语法起始处断段，不吞 `#tag` 与非表格 `|` 文本)
    const paraLines: string[] = [];
    while (i < lines.length) {
      const cur = (lines[i] ?? '').trim();
      if (
        cur === '' ||
        HEADING_LINE_RE.test(cur) ||
        cur.startsWith('```') ||
        cur.startsWith('> ') ||
        isMarkdownTableStart(lines, i) ||
        /^[-*]\s+/.test(cur) ||
        /^\d+\.\s+/.test(cur)
      ) {
        break;
      }
      paraLines.push(cur);
      i += 1;
    }
    if (paraLines.length > 0) {
      blocks.push({
        kind: 'paragraph',
        tokens: parseMarkdownInline(paraLines.join(' ')),
      });
    } else {
      i += 1;
    }
  }

  return { blocks, toc };
}

/** 快捷提取文档的 `H2` 目录清单。 */
export function extractMarkdownToc(
  content: string,
  anchorPrefix = 'doc-sec',
): readonly MarkdownTocItem[] {
  return parseMarkdownDocument(content, anchorPrefix).toc;
}
