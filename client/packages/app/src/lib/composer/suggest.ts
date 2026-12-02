import type {
  ComposerChatRef,
  ComposerSkill,
  ComposerSlashCommand,
  ComposerSuggestItem,
  ComposerTriggerKind,
  ComposerTriggerMatch,
} from './types';

import type { HarnessId, WorkbenchBot, WorkspaceFile } from '@/lib/api';

/** 内置丰富 Skill 目录，覆盖 Project / Personal / Bot / Plugin 四类来源标。 */
export const DEFAULT_COMPOSER_SKILLS: readonly ComposerSkill[] = [
  {
    id: 'code-review',
    name: 'code-review',
    summary: {
      zh: '按架构、并发与安全四维审查当前变更',
      en: 'Four-pillar architecture, concurrency & security review',
    },
    description: {
      zh: '逐文件检查当前分支或工作区 Diff，按正确性、异步安全、边界约束与可维护性输出可落地的行级修订清单，避免表面格式噪音。',
      en: 'Audits the active branch or working-tree diff line by line across correctness, async safety, module boundaries, and maintainability, returning an actionable checklist without formatting nitpicks.',
    },
    source: 'project',
    sourcePath: '.agents/skills/code-review/SKILL.md',
  },
  {
    id: 'interface-design',
    name: 'interface-design',
    summary: {
      zh: '工作台层级、语义 Token 与微交互精修',
      en: 'Workbench hierarchy, semantic tokens & micro-interaction craft',
    },
    description: {
      zh: '围绕桌面工作台高密度交互场景，收敛视觉层级、明暗双主题对比度、键盘焦点路径与动效节制纪律，输出零硬编码色值组件。',
      en: 'Guides high-density workbench layout hierarchy, light/dark token contrast, keyboard focus rings, and restrained motion while enforcing zero hardcoded color literals.',
    },
    source: 'personal',
    sourcePath: '~/.gemini/config/skills/interface-design/SKILL.md',
  },
  {
    id: 'pr-summary',
    name: 'pr-summary',
    summary: {
      zh: '汇总提交变更、测试证据与风险回滚说明',
      en: 'Summarize diff scope, verification evidence & rollback notes',
    },
    description: {
      zh: '读取提交历史与变更文件统计，生成结构化 PR 说明：目标、核心改动、实测输出与人工审阅关注点，并剥离多余署名行。',
      en: 'Reads commit log and diff stats to draft a structured PR brief covering intent, core changes, verified test counts, and human review hotspots.',
    },
    source: 'bot',
    sourcePath: '~/.ello/bots/dev-lead/skills/pr-summary/SKILL.md',
  },
  {
    id: 'browser-qa',
    name: 'browser-qa',
    summary: {
      zh: '四象限主题与双语浏览器交互实测巡检',
      en: 'Four-quadrant theme & bilingual interactive browser QA',
    },
    description: {
      zh: '在 Dark/Light 与中英双语组合下覆盖 1440×900 与 1024×720 双视口，核验控制台零报错、零截断溢出与无障碍键盘可达性。',
      en: 'Exercises real clicks and keyboard shortcuts across Dark/Light and zh-CN/en at 1440x900 and 1024x720, asserting zero console errors, clipping, or accessibility violations.',
    },
    source: 'plugin',
    sourcePath: 'plugins/qa-suite/skills/browser-qa/SKILL.md',
  },
  {
    id: 'dep-audit',
    name: 'dep-audit',
    summary: {
      zh: '检查许可证合规、漏洞公告与传递依赖膨胀',
      en: 'Inspect licenses, CVEs & transitive dependency bloat',
    },
    description: {
      zh: '扫描 lockfile 与新增依赖，核对 MIT / Apache-2.0 许可边界，标记高危 CVE 或异常体积增长并给出轻量替代建议。',
      en: 'Scans lockfiles and added packages to verify permissive license boundaries, flag CVEs or unexpected bundle growth, and propose lean alternatives.',
    },
    source: 'project',
    sourcePath: '.agents/skills/dep-audit/SKILL.md',
  },
];

/** 工作台通用内置斜杠命令。 */
const BUILTIN_SLASH_COMMANDS: readonly ComposerSlashCommand[] = [
  {
    id: 'cmd:/compact',
    command: '/compact',
    description: {
      zh: '压缩当前会话上下文释放空间',
      en: 'Compact conversation context to free space',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/plan',
    command: '/plan',
    description: {
      zh: '先拆解步骤与方案再动手修改',
      en: 'Draft a step-by-step plan before editing',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/review',
    command: '/review',
    description: {
      zh: '审阅当前分支改动与代码 Diff',
      en: 'Review current branch changes and diff',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/btw',
    command: '/btw',
    description: {
      zh: '在右侧栏开启旁路分支追问',
      en: 'Ask a side question in a fork beside this chat',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/fork',
    command: '/fork',
    description: {
      zh: '从最新回复派生独立分支会话',
      en: 'Fork this chat from its latest response',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/diff',
    command: '/diff',
    description: {
      zh: '打开右侧工作区代码变更面板',
      en: 'Open workspace diff panel',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/terminal',
    command: '/terminal',
    description: {
      zh: '打开内置终端标签页',
      en: 'Open built-in terminal',
    },
    source: 'builtin',
  },
  {
    id: 'cmd:/soul',
    command: '/soul',
    description: {
      zh: '查看当前 Bot 的 SOUL.md 人设',
      en: 'Inspect the active Bot SOUL.md persona',
    },
    source: 'builtin',
  },
];

/** 各 Harness 原生动态水合斜杠命令目录。 */
const PROVIDER_SLASH_COMMANDS: Record<
  HarnessId,
  readonly ComposerSlashCommand[]
> = {
  claude: [
    {
      id: 'provider:claude:/context',
      command: '/context',
      description: {
        zh: '查看 Claude 上下文 token 详细分布',
        en: 'Inspect Claude context token breakdown',
      },
      source: 'provider',
    },
    {
      id: 'provider:claude:/autocompact',
      command: '/autocompact',
      description: {
        zh: '设置或切换自动压缩阈值',
        en: 'Configure autocompact threshold',
      },
      source: 'provider',
    },
    {
      id: 'provider:claude:/fast',
      command: '/fast',
      description: {
        zh: '切换 Claude Fast 极速推理模式',
        en: 'Toggle Claude Fast response mode',
      },
      source: 'provider',
    },
    {
      id: 'provider:claude:/mcp',
      command: '/mcp',
      description: {
        zh: '管理已挂载的 MCP Server 连接',
        en: 'Inspect and manage connected MCP servers',
      },
      source: 'provider',
    },
    {
      id: 'provider:claude:/security-review',
      command: '/security-review',
      description: {
        zh: '执行变更安全漏洞专项审计',
        en: 'Run security audit over pending changes',
      },
      source: 'provider',
    },
    {
      id: 'provider:claude:/usage',
      command: '/usage',
      description: {
        zh: '查看本次会话消耗与缓存命中率',
        en: 'Show session token cost and cache hit rate',
      },
      source: 'provider',
    },
  ],
  agy: [
    {
      id: 'provider:agy:/goal',
      command: '/goal',
      description: {
        zh: '设定长程目标模式直至全部验收通过',
        en: 'Run in thorough goal-driven mode until verified',
      },
      source: 'provider',
    },
    {
      id: 'provider:agy:/grill-me',
      command: '/grill-me',
      description: {
        zh: '通过交互式追问对齐架构与边界决策',
        en: 'Align design decisions via focused Q&A',
      },
      source: 'provider',
    },
    {
      id: 'provider:agy:/schedule',
      command: '/schedule',
      description: {
        zh: '创建定时或周期性自动化任务',
        en: 'Create a recurring or one-shot scheduled task',
      },
      source: 'provider',
    },
    {
      id: 'provider:agy:/browser',
      command: '/browser',
      description: {
        zh: '启动内嵌浏览器交互实测与页面验证',
        en: 'Launch browser verification against live preview',
      },
      source: 'provider',
    },
    {
      id: 'provider:agy:/learn',
      command: '/learn',
      description: {
        zh: '沉淀复盘经验至长期工作流记忆',
        en: 'Persist solved workflow lessons for future runs',
      },
      source: 'provider',
    },
  ],
  codex: [
    {
      id: 'provider:codex:/approvals',
      command: '/approvals',
      description: {
        zh: '查看或调整 Codex 沙箱审批策略',
        en: 'Inspect or adjust Codex sandbox approvals',
      },
      source: 'provider',
    },
    {
      id: 'provider:codex:/model',
      command: '/model',
      description: {
        zh: '切换 Codex 推理模型与思考档位',
        en: 'Switch Codex model and reasoning level',
      },
      source: 'provider',
    },
    {
      id: 'provider:codex:/status',
      command: '/status',
      description: {
        zh: '输出当前 Codex 会话与配额状态',
        en: 'Print active Codex thread and rate status',
      },
      source: 'provider',
    },
  ],
  native: [
    {
      id: 'provider:native:/memory',
      command: '/memory',
      description: {
        zh: '检索或整理当前 Bot 长期记忆文件',
        en: 'Inspect or tidy active Bot memory files',
      },
      source: 'provider',
    },
    {
      id: 'provider:native:/mcp',
      command: '/mcp',
      description: {
        zh: '查看内置引擎已注册的工具与 MCP',
        en: 'List registered tools and MCP endpoints',
      },
      source: 'provider',
    },
  ],
};

/** 取文件路径基名。 */
export function fileBaseName(path: string): string {
  const idx = path.lastIndexOf('/');
  return idx >= 0 ? path.slice(idx + 1) : path;
}

/**
 * 在当前段落光标前的文本中识别 `@`、`$`、`/` 三类触发器。
 * 文本中的行内原子节点以 `'\uFFFC'` 占位（长度 1，与 ProseMirror nodeSize=1 对齐）。
 */
export function findComposerTriTrigger(
  textBeforeCursor: string,
  blockStartPos: number,
): ComposerTriggerMatch | null {
  const match = /(?:^|[\s\uFFFC])([@$/])([a-zA-Z0-9._:/-]*)$/.exec(
    textBeforeCursor,
  );
  if (!match) return null;
  const symbol = match[1];
  const query = match[2] ?? '';
  const triggerLen = query.length + 1;
  const cursorOffset = textBeforeCursor.length;
  const from = blockStartPos + cursorOffset - triggerLen;
  const to = blockStartPos + cursorOffset;

  let kind: ComposerTriggerKind;
  if (symbol === '@') kind = 'mention';
  else if (symbol === '$') kind = 'skill';
  else kind = 'slash';

  return { kind, from, to, query };
}

/** 按当前 Harness 动态水合 `/` 命令集，并保留 `/skill:<name>` 镜像条目。 */
export function buildProviderSlashCommands(
  engine: HarnessId,
  skills: readonly ComposerSkill[],
): ComposerSlashCommand[] {
  const seen = new Set<string>();
  const combined: ComposerSlashCommand[] = [];

  for (const cmd of [
    ...BUILTIN_SLASH_COMMANDS,
    ...PROVIDER_SLASH_COMMANDS[engine],
  ]) {
    if (seen.has(cmd.command)) continue;
    seen.add(cmd.command);
    combined.push(cmd);
  }

  for (const skill of skills) {
    const mirrorCmd = `/skill:${skill.name}`;
    if (seen.has(mirrorCmd)) continue;
    seen.add(mirrorCmd);
    combined.push({
      id: `skill-mirror:${skill.id}`,
      command: mirrorCmd,
      description: skill.summary,
      source: 'skill_mirror',
      skill,
    });
  }

  return combined;
}

export interface BuildSuggestOptions {
  kind: ComposerTriggerKind;
  query: string;
  engine: HarnessId;
  bots: readonly WorkbenchBot[];
  files: Record<string, WorkspaceFile>;
  skills: readonly ComposerSkill[];
  chatsByBot: ReadonlyMap<string, readonly ComposerChatRef[]>;
  /** 若用户在 `@` 弹窗中已钻入某 Bot 的 `Chats >` 子列表，则传入该 Bot ID。 */
  drillBotId?: string | null;
}

/** 构造三触发器（含 `@bot > Chats` 二级钻取）补全列表。 */
export function buildTriSuggestItems({
  kind,
  query,
  engine,
  bots,
  files,
  skills,
  chatsByBot,
  drillBotId = null,
}: BuildSuggestOptions): ComposerSuggestItem[] {
  const q = query.trim().toLowerCase();

  if (kind === 'skill') {
    return skills
      .filter(
        (skill) =>
          !q ||
          skill.name.toLowerCase().includes(q) ||
          skill.summary.zh.toLowerCase().includes(q) ||
          skill.summary.en.toLowerCase().includes(q) ||
          skill.description.zh.toLowerCase().includes(q) ||
          skill.description.en.toLowerCase().includes(q),
      )
      .map((skill) => ({
        kind: 'skill',
        id: `skill:${skill.id}`,
        skill,
      }));
  }

  if (kind === 'slash') {
    const allCommands = buildProviderSlashCommands(engine, skills);
    return allCommands
      .filter(
        (cmd) =>
          !q ||
          cmd.command.slice(1).toLowerCase().includes(q) ||
          cmd.description.zh.toLowerCase().includes(q) ||
          cmd.description.en.toLowerCase().includes(q),
      )
      .map((command) => ({
        kind: 'command',
        id: command.id,
        command,
      }));
  }

  if (drillBotId) {
    const chats = chatsByBot.get(drillBotId) ?? [];
    const effectiveQ = q && drillBotId.toLowerCase().startsWith(q) ? '' : q;
    return chats
      .filter(
        (chat) =>
          !effectiveQ ||
          chat.title.toLowerCase().includes(effectiveQ) ||
          (chat.branch?.toLowerCase().includes(effectiveQ) ?? false),
      )
      .map((chat) => ({
        kind: 'chat',
        id: `chat:${chat.sessionId}`,
        chat,
      }));
  }

  const matchedBots: ComposerSuggestItem[] = bots
    .filter(
      (bot) =>
        !q ||
        bot.id.toLowerCase().includes(q) ||
        bot.role.zh.toLowerCase().includes(q) ||
        bot.role.en.toLowerCase().includes(q),
    )
    .map((bot) => ({
      kind: 'bot',
      id: `bot:${bot.id}`,
      bot,
      chats: chatsByBot.get(bot.id) ?? [],
    }));

  const matchedFiles: ComposerSuggestItem[] = Object.keys(files)
    .filter(
      (path) =>
        !q ||
        path.toLowerCase().includes(q) ||
        fileBaseName(path).toLowerCase().includes(q),
    )
    .map((path) => ({
      kind: 'file',
      id: `file:${path}`,
      path,
    }));

  return [...matchedBots, ...matchedFiles];
}
