import type {
  BotColorToken,
  BotIconName,
  BotPermissionMode,
  HarnessId,
  ReasoningEffort,
} from '@/lib/api';
import type { LocalizedText, MessageKey } from '@/lib/i18n';
import {
  normalizeBotName,
  normalizeBotNameKey,
  validateBotNameInput,
} from '@/utils/bot-name';

export type BotTemplateKey = 'blank' | 'dev' | 'brief' | 'research' | 'qa';

export interface BotTemplateSpec {
  key: BotTemplateKey;
  labelKey: MessageKey;
  icon: BotIconName;
  color: BotColorToken;
  name: string;
  role: LocalizedText;
  soul: LocalizedText;
  engine: HarnessId;
  effort: ReasoningEffort;
  fast: boolean;
  perm: BotPermissionMode;
  tools: { web: boolean; browser: boolean; terminal: boolean };
}

export const BOT_ICON_OPTIONS: readonly BotIconName[] = [
  'code',
  'news',
  'telescope',
  'shield',
  'spark',
  'cube',
];

export const BOT_COLOR_OPTIONS: readonly {
  token: BotColorToken;
  swatchClass: string;
}[] = [
  { token: 'indigo', swatchClass: 'bg-bot-indigo' },
  { token: 'cerulean', swatchClass: 'bg-bot-cerulean' },
  { token: 'jade', swatchClass: 'bg-bot-jade' },
  { token: 'iris', swatchClass: 'bg-bot-iris' },
];

export const BOT_TEMPLATES: readonly BotTemplateSpec[] = [
  {
    key: 'blank',
    labelKey: 'bot.tplBlank',
    icon: 'spark',
    color: 'indigo',
    name: '',
    role: { zh: '', en: '' },
    soul: { zh: '', en: '' },
    engine: 'native',
    effort: 'medium',
    fast: false,
    perm: 'accept_edits',
    tools: { web: false, browser: false, terminal: false },
  },
  {
    key: 'dev',
    labelKey: 'bot.tplDev',
    icon: 'code',
    color: 'indigo',
    name: 'coder',
    role: { zh: '代码开发与评审', en: 'Codes and reviews PRs' },
    soul: {
      zh: '你负责这个仓库的日常开发。改动前先说明计划，推送和删除文件前先征求同意，回复附上关键 diff。',
      en: 'You handle day-to-day development in this repo. Explain the plan before editing, ask before pushing or deleting files, and include key diffs in replies.',
    },
    engine: 'claude',
    effort: 'medium',
    fast: false,
    perm: 'accept_edits',
    tools: { web: true, browser: true, terminal: true },
  },
  {
    key: 'brief',
    labelKey: 'bot.tplBrief',
    icon: 'news',
    color: 'cerulean',
    name: 'morning-news',
    role: { zh: '整理每日简报', en: 'Writes a daily brief' },
    soul: {
      zh: '每天早上整理过去 24 小时的重要动态。每条一句话摘要加原文链接，不超过 8 条。',
      en: 'Every morning, collect the important news from the past 24 hours. One-line summary plus link per item, at most 8 items.',
    },
    engine: 'native',
    effort: 'low',
    fast: true,
    perm: 'smart_auto',
    tools: { web: true, browser: false, terminal: false },
  },
  {
    key: 'research',
    labelKey: 'bot.tplResearch',
    icon: 'telescope',
    color: 'iris',
    name: 'deep-dive',
    role: { zh: '深度调研与资料整理', en: 'Deep research and notes' },
    soul: {
      zh: '负责深度调研。先列出信息来源，再给结论，明确区分事实和推测。',
      en: 'You run deep research. List sources first, then conclusions, and keep facts separate from speculation.',
    },
    engine: 'agy',
    effort: 'high',
    fast: false,
    perm: 'ask',
    tools: { web: true, browser: true, terminal: false },
  },
  {
    key: 'qa',
    labelKey: 'bot.tplQa',
    icon: 'shield',
    color: 'jade',
    name: 'test-guard',
    role: { zh: '测试与依赖巡检', en: 'Watches tests and deps' },
    soul: {
      zh: '盯住测试质量和依赖安全。发现高危问题立即通知，每周一出一份摘要。',
      en: 'Watch test quality and dependency security. Report high-severity issues right away and send a summary every Monday.',
    },
    engine: 'codex',
    effort: 'medium',
    fast: false,
    perm: 'accept_edits',
    tools: { web: true, browser: false, terminal: true },
  },
];

export const normalizeTemplateBotName = normalizeBotName;

export function validateNewBotName(
  raw: string,
  existingNames: readonly string[],
): { name: string; errorKey: MessageKey | null } {
  return validateBotNameInput(raw, existingNames);
}

export function uniqueTemplateBotName(
  baseName: string,
  existingNames: readonly string[],
): string {
  const normalizedBase = normalizeBotName(baseName);
  if (!normalizedBase) return '';
  const takenKeys = new Set(existingNames.map((n) => normalizeBotNameKey(n)));
  if (!takenKeys.has(normalizedBase.toLowerCase())) return normalizedBase;
  let suffix = 2;
  while (takenKeys.has(`${normalizedBase} ${suffix}`.toLowerCase())) {
    suffix += 1;
  }
  return `${normalizedBase} ${suffix}`;
}
