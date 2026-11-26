import type { Credentials, ShellOptions } from '@/features/connection';
import type {
  Instructions,
  MemoryProblem,
  MemoryTopic,
  MemoryTopicSummary,
  Timer,
} from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { DreamRun } from '@/store/shell';

export const STORY_ERROR: ErrorView = {
  code: 'A0001',
  text: '无法连接到外壳，请检查外壳进程是否仍在运行。',
  detail: null,
};

/** 挂起 token 读取，让内部 ConnectionProvider 的 shell 保持为 null，避免覆盖故事状态。 */
export const IDLE_CREDENTIALS: Credentials = {
  localAvailable: true,
  load: () => new Promise(() => undefined),
  save: () => Promise.resolve(),
  clear: () => Promise.resolve(),
};

export const IDLE_SHELL_OPTIONS: ShellOptions = {
  fetch: () => new Promise(() => undefined),
  sleep: () => new Promise(() => undefined),
  wait: 25,
  healthRefresh: 0,
};

export const SAMPLE_TOPICS: MemoryTopicSummary[] = [
  {
    name: 'owner-role',
    description: '后端工程师，熟悉 Python 和 SQLAlchemy，偏好简洁直接的答复。',
    type: 'user',
    revision: 'rev-1',
    updated_at: '2026-11-24T09:15:00Z',
  },
  {
    name: 'commit-prefix',
    description: '提交信息用中文，不写工作包编号，不加 Co-Authored-By。',
    type: 'feedback',
    revision: 'rev-2',
    updated_at: '2026-11-25T16:40:00Z',
  },
  {
    name: 'm3-openapi-plan',
    description: 'M3 阶段导出 openapi.json，前端随后接入 openapi-fetch。',
    type: 'project',
    revision: 'rev-3',
    updated_at: '2026-11-26T04:10:00Z',
  },
  {
    name: 'linear-team-keys',
    description: 'Linear 团队标识：CORE 对应内核，APP 对应桌面与 Web 客户端。',
    type: 'reference',
    revision: 'rev-4',
    updated_at: '2026-11-20T11:30:00Z',
  },
];

export const SAMPLE_PROBLEMS: MemoryProblem[] = [
  {
    file: 'broken-frontmatter.md',
    message: '缺少必填字段 description，无法解析 frontmatter。',
    revision: 'prob-1',
  },
];

export const OVERFLOW_TOPICS: MemoryTopicSummary[] = [
  ...SAMPLE_TOPICS,
  ...Array.from({ length: 14 }, (_, index) => ({
    name: `long-topic-entry-for-scroll-and-truncation-verification-${index + 1}`,
    description: `第 ${index + 1} 条超长记忆描述：用于在 Storybook 中验证列表滚动、多行描述截断以及长文件名在窄容器下的换行与对齐表现。`,
    type:
      (['user', 'feedback', 'project', 'reference'] as const)[index % 4] ??
      'user',
    revision: `rev-extra-${index + 1}`,
    updated_at: '2026-11-26T06:00:00Z',
  })),
];

export const OVERFLOW_PROBLEMS: MemoryProblem[] = [
  ...SAMPLE_PROBLEMS,
  {
    file: 'nested/directory/very-long-unreadable-memory-file-name-with-invalid-yaml-header.md',
    message:
      'YAML frontmatter 解析失败：unexpected end of stream while scanning a quoted scalar at line 4, column 12.',
    revision: 'prob-2',
  },
  {
    file: 'empty-file.md',
    message: '文件内容为空，缺少 frontmatter 分隔符。',
    revision: 'prob-3',
  },
];

export const SAMPLE_TOPIC_DETAIL: MemoryTopic = {
  name: 'commit-prefix',
  description: '提交信息用中文，不写工作包编号，不加 Co-Authored-By。',
  type: 'feedback',
  revision: 'rev-2',
  updated_at: '2026-11-25T16:40:00Z',
  body: [
    '## 提交规范',
    '',
    '- 全部 commit message 使用简洁中文；',
    '- 不要包含工作包编号、决策编号或文档路径；',
    '- 绝对不要添加 `Co-Authored-By` 署名行。',
    '',
    '```bash',
    'git commit -m "补齐记忆与设置模块的 Storybook 状态矩阵"',
    '```',
  ].join('\n'),
};

export const OVERFLOW_TOPIC_DETAIL: MemoryTopic = {
  name: 'very-long-architecture-and-deployment-checklist-for-production-release-v2',
  description:
    '这是一条用于测试超长标题、超长描述与多段落 Markdown 正文滚动和换行表现的记忆条目，包含代码块、列表与长链接文本。',
  type: 'project',
  revision: 'rev-overflow',
  updated_at: '2026-11-26T06:30:00Z',
  body: Array.from(
    { length: 10 },
    (_, i) =>
      `## 第 ${i + 1} 节：检查项与背景说明\n\n` +
      `请确保在每次发布前核对以下配置路径 \`/Users/owner/.ello/config/production-cluster-${i + 1}/service-manifest.toml\`，并确认所有异步任务队列已排空。\n\n` +
      `- 检查数据库连接池上限与超时配置\n` +
      `- 确认飞书长连接心跳状态正常\n` +
      `- 验证静态资源构建产物大小未超过阈值\n`,
  ).join('\n'),
};

export const SAMPLE_INSTRUCTIONS: Instructions = {
  agents_md: {
    revision: 'inst-1',
    text: '# 全局约定\n\n- 回答优先给结论，再给依据。\n- 修改公共契约前先与主人确认。\n',
  },
  ello_md: {
    revision: 'inst-2',
    text: '# Ello 补充\n\n- 每天早上 9 点整理今日待办并发送到飞书。\n',
  },
};

export const EMPTY_INSTRUCTIONS: Instructions = {
  agents_md: { revision: null, text: '' },
  ello_md: { revision: null, text: '' },
};

export const OVERFLOW_INSTRUCTIONS: Instructions = {
  agents_md: {
    revision: 'inst-long-1',
    text: Array.from(
      { length: 24 },
      (_, i) =>
        `${i + 1}. 规则条目：当处理超长上下文与多模块协作时，始终保持单向依赖边界清晰，并在提交前执行完整类型与无障碍检查。`,
    ).join('\n'),
  },
  ello_md: {
    revision: 'inst-long-2',
    text: Array.from(
      { length: 20 },
      (_, i) =>
        `- [偏好 ${i + 1}] 周报与每日简报请按「已完成 / 进行中 / 阻塞项」三段整理。`,
    ).join('\n'),
  },
};

export const DREAM_TIMER: Timer = {
  id: 1,
  kind: 'schedule',
  name: 'dream',
  prompt: '整理记忆',
  cron: '0 4 * * *',
  timezone: 'Asia/Shanghai',
  next_fire_at: '2026-11-27T04:00:00Z',
  next_fire_local: '2026-11-27T04:00:00+08:00',
  status: 'active',
  created_by: 'system',
  session_id: null,
  last_fired_at: '2026-11-26T04:00:00Z',
  skipped: 0,
  created_at: '2026-11-01T00:00:00Z',
};

export const SAMPLE_DREAM_RUNS: DreamRun[] = [
  {
    sessionId: 'dream-run-1',
    title: '凌晨整理',
    createdAt: '2026-11-26T04:00:00Z',
    updatedAt: '2026-11-26T04:02:00Z',
    running: false,
    lastRunStatus: 'completed',
    writes: [
      { name: 'm3-openapi-plan', operation: 'created' },
      { name: 'commit-prefix', operation: 'updated' },
    ],
    deletes: ['outdated-temp-note'],
    detail: 'ready',
    truncated: false,
  },
  {
    sessionId: 'dream-run-2',
    title: '凌晨整理',
    createdAt: '2026-11-25T04:00:00Z',
    updatedAt: '2026-11-25T04:01:00Z',
    running: false,
    lastRunStatus: 'completed',
    writes: [],
    deletes: [],
    detail: 'ready',
    truncated: false,
  },
];

export const OVERFLOW_DREAM_RUNS: DreamRun[] = [
  {
    sessionId: 'dream-run-live',
    title: '凌晨整理',
    createdAt: '2026-11-26T04:00:00Z',
    updatedAt: '2026-11-26T04:05:00Z',
    running: true,
    lastRunStatus: null,
    writes: Array.from({ length: 8 }, (_, i) => ({
      name: `consolidated-topic-item-${i + 1}`,
      operation: i % 2 === 0 ? 'created' : 'updated',
    })),
    deletes: ['stale-note-1', 'stale-note-2', 'stale-note-3'],
    detail: 'ready',
    truncated: true,
  },
  ...Array.from({ length: 8 }, (_, i) => ({
    sessionId: `dream-run-hist-${i + 1}`,
    title: '凌晨整理',
    createdAt: `2026-11-${String(24 - i).padStart(2, '0')}T04:00:00Z`,
    updatedAt: `2026-11-${String(24 - i).padStart(2, '0')}T04:02:00Z`,
    running: false,
    lastRunStatus: i === 2 ? ('failed' as const) : ('completed' as const),
    writes: [{ name: `owner-preference-${i + 1}`, operation: 'updated' }],
    deletes: [],
    detail: i === 2 ? ('error' as const) : ('ready' as const),
    truncated: false,
  })),
];
