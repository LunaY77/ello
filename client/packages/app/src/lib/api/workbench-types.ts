import type { LocalizedText } from '../i18n';

export type HarnessId = 'claude' | 'agy' | 'codex' | 'native';
export type BotColorToken = 'indigo' | 'cerulean' | 'jade' | 'iris';
export type BotIconName =
  'code' | 'news' | 'telescope' | 'shield' | 'spark' | 'cube';
export type PermissionMode = 'inherit' | 'ask' | 'default' | 'turbo';
export type SessionPermissionMode = Exclude<PermissionMode, 'inherit'>;
export type ReasoningEffort =
  'default' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';
export type BotStatus = 'running' | 'sched' | 'watch' | 'idle';
export type ComputerTarget = 'local' | 'cloud';

export interface HarnessSpec {
  id: HarnessId;
  label: LocalizedText;
  short: string;
  version: string;
  models: readonly string[];
}

export const HARNESSES: Record<HarnessId, HarnessSpec> = {
  claude: {
    id: 'claude',
    label: { zh: 'Claude Code', en: 'Claude Code' },
    short: 'Claude',
    version: '2.1',
    models: [
      'Claude Opus 5.5',
      'Claude Sonnet 5.5',
      'Claude Haiku 5.5',
      'Claude Fable 5.1',
    ],
  },
  agy: {
    id: 'agy',
    label: { zh: 'Antigravity', en: 'Antigravity' },
    short: 'Antigravity',
    version: 'agy 1.5.19',
    models: ['Gemini 4 Hydrogen', 'Gemini 4 Neon Max', 'Gemini 4 Flash'],
  },
  codex: {
    id: 'codex',
    label: { zh: 'Codex', en: 'Codex' },
    short: 'Codex',
    version: 'codex 0.64',
    models: ['GPT-5.5 Codex', 'GPT-5.5 Codex Mini', 'o5 Pro'],
  },
  native: {
    id: 'native',
    label: { zh: 'Ello 内置', en: 'Ello built-in' },
    short: 'Ello',
    version: 'ello-core 0.9.0',
    models: ['Ello Lite', 'DeepSeek V4'],
  },
};

export const HARNESS_ORDER: readonly HarnessId[] = [
  'claude',
  'agy',
  'codex',
  'native',
];

export const REASONING_EFFORTS: readonly ReasoningEffort[] = [
  'default',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
];

export const EFFORT_SHORT: Record<ReasoningEffort, string> = {
  default: 'Default',
  low: 'Low',
  medium: 'Med',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
};

export interface BotSkillDef {
  id: string;
  name: LocalizedText;
}

export const BOT_SKILLS: readonly BotSkillDef[] = [
  { id: 'review', name: { zh: '代码评审', en: 'Code review' } },
  { id: 'pr-sum', name: { zh: 'PR 摘要', en: 'PR summary' } },
  { id: 'audit', name: { zh: '依赖审计', en: 'Dependency audit' } },
  { id: 'digest', name: { zh: '资讯摘要', en: 'News digest' } },
];

export interface BotMemoryEntry {
  id: string;
  text: LocalizedText;
  date: string;
}

export interface WorkbenchBot {
  id: string;
  icon: BotIconName;
  color: BotColorToken;
  /** 图片头像：`preset:<key>` 内置插画，或用户上传的 data URL / 图片 URL。 */
  avatar?: string;
  role: LocalizedText;
  status: BotStatus;
  meta?: string;
  enabled: boolean;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: PermissionMode;
  computer: ComputerTarget;
  projects: string[];
  skills: string[];
  tools: { web: boolean; browser: boolean; term: boolean };
  patrol: { on: boolean; every: string };
  memTidy: { on: boolean };
  mute: boolean;
  notify: { ask: boolean; done: boolean; fail: boolean };
  soul: string;
  memory: BotMemoryEntry[];
}

export interface WorkbenchProject {
  id: string;
  name: string;
  path: string;
  defaultBot: string;
}

export interface SessionWorkbenchMeta {
  sessionId: string;
  botId: string;
  projectId: string | null;
  isHome?: boolean;
  branch: string;
  pr?: string;
  pinned: boolean;
  unread: boolean;
  muted: boolean;
  archived: boolean;
  model?: string;
  effort?: ReasoningEffort;
  fast?: boolean;
  perm?: SessionPermissionMode;
  ctxTokens: number;
  ctxPrevTokens: number;
}

export interface CodeComment {
  id: string;
  sessionId: string;
  file: string;
  startLine: number;
  endLine: number;
  text: LocalizedText;
}

export interface WorkbenchInboxItem {
  id: string;
  kind: 'cmd' | 'choice' | 'fail';
  botId: string;
  minsAgo: number;
  sessionId: string;
  state: 'pending' | 'done' | 'rejected' | 'ignored';
  title: LocalizedText;
  command?: string;
  options?: { id: string; label: LocalizedText; recommended?: boolean }[];
  selectedOption?: string;
  note?: string;
}

export interface WorkbenchWorkflow {
  id: string;
  name: LocalizedText;
  days: 'everyDay' | 'weekdays' | 'monday' | 'friday';
  time: string;
  botId: string;
  toConnector: string;
  enabled: boolean;
  lastStatus: 'idle' | 'running' | 'done';
}

export interface WorkbenchConnector {
  id: string;
  name: LocalizedText;
  mark: string;
  kind: 'qq' | 'feishu' | 'generic';
  connected: boolean;
  mode?: 'forward' | 'reverse';
  endpoint?: string;
  appId?: string;
  whitelist: number;
  allowBots: string[];
  defaultBot: string;
}

export interface WorkspaceFile {
  path: string;
  language: 'python' | 'css' | 'typescript';
  modifiedLines: number[];
  source: string;
}

export interface WorkspaceTreeNode {
  depth: number;
  dir?: string;
  file?: string;
}

export interface WorkspaceDiffLine {
  kind: 'hunk' | 'ctx' | 'add' | 'del';
  oldLine?: number;
  newLine?: number;
  text: string;
}

export interface WorkspaceDiffFile {
  file: string;
  added: number;
  deleted: number;
  lines: WorkspaceDiffLine[];
}

export interface WorkspacePr {
  number: string;
  title: LocalizedText;
  authorBot: string;
  sourceBranch: string;
  targetBranch: string;
  status: 'open' | 'merged';
  checks: string[];
}

export interface WorkbenchSnapshot {
  bots: WorkbenchBot[];
  projects: WorkbenchProject[];
  sessionMeta: Record<string, SessionWorkbenchMeta>;
  comments: CodeComment[];
  inbox: WorkbenchInboxItem[];
  workflows: WorkbenchWorkflow[];
  connectors: WorkbenchConnector[];
  files: Record<string, WorkspaceFile>;
  tree: WorkspaceTreeNode[];
  diffs: WorkspaceDiffFile[];
  prs: WorkspacePr[];
}

export interface CreateBotInput {
  id: string;
  icon: BotIconName;
  color: BotColorToken;
  avatar?: string;
  role: string;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: PermissionMode;
  projects: string[];
  tools: { web: boolean; browser: boolean; term: boolean };
  channels: string[];
  soul: string;
}

export interface CreateProjectInput {
  name: string;
  path: string;
  defaultBot: string;
}

export interface CreateWorkflowInput {
  name: string;
  days: WorkbenchWorkflow['days'];
  time: string;
  botId: string;
  toConnector: string;
}

export interface CreateSessionInput {
  title?: string;
  botId: string;
  projectId: string | null;
  branch?: string;
  model?: string;
  effort?: ReasoningEffort;
  fast?: boolean;
  perm?: SessionPermissionMode;
}

export interface TerminalExecResult {
  command: string;
  output: string;
  ok: boolean;
}

export interface WorkspaceDirEntry {
  name: string;
  path: string;
  isGitRepo?: boolean;
}

export interface WorkspaceDirListing {
  path: string;
  parent: string | null;
  entries: WorkspaceDirEntry[];
}
