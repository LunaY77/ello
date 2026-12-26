import type { Locale } from '@/lib/i18n';

/** 测试与 Storybook 专用记忆整理审计样例数据工厂（严禁被生产源码引用）。 */
export function createSampleMemoryTidyRun(
  botId: string,
  locale: Locale = 'zh-CN',
) {
  const isEn = locale === 'en';
  const baseDiff = isEn
    ? [
        '@@ -3,5 +3,7 @@',
        ' - [owner-role](memory/owner-role.md): Backend engineer working primarily in Python and Go',
        '-- [session-auth](memory/session-auth.md): Draft session authentication convention',
        '+- [commit-prefix](memory/commit-prefix.md): Use Conventional Commits without Co-Authored-By trailers',
        '+- [sqlite-wal-uow](memory/sqlite-wal-uow.md): Always use BEGIN IMMEDIATE for write transactions to avoid SQLITE_BUSY',
      ].join('\n')
    : [
        '@@ -3,5 +3,7 @@',
        ' - [owner-role](memory/owner-role.md): 后端工程师，主要写 Python 和 Go',
        '-- [session-auth](memory/session-auth.md): 会话鉴权草稿约定',
        '+- [commit-prefix](memory/commit-prefix.md): 提交信息用中文，使用 Conventional Commits 且不加署名行',
        '+- [sqlite-wal-uow](memory/sqlite-wal-uow.md): 写事务统一使用 BEGIN IMMEDIATE，避免 SQLITE_BUSY',
      ].join('\n');

  return {
    id: `tidy_${botId}_sample`,
    botId,
    createdAt: '2026-12-01T02:15:00.000Z',
    sessionsScanned: 9,
    durationMs: 3840,
    changesCount: 3,
    status: 'completed' as const,
    diffSummary: {
      adds: [
        {
          uri: `ello://bots/${botId}/memory/sqlite-wal-uow`,
          summary: isEn
            ? 'Recorded SQLite WAL write rule: always use BEGIN IMMEDIATE and keep write transactions under 10ms.'
            : '记录了 SQLite WAL 写入规范：统一使用 BEGIN IMMEDIATE 并控制短事务 < 10ms。',
        },
      ],
      updates: [
        {
          uri: `ello://bots/${botId}/memory/commit-prefix`,
          before_rev: 'sha256:9a41c0',
          after_rev: 'sha256:e71b2f',
          summary: isEn
            ? 'Updated Conventional Commits prefix guideline and no-Co-Authored-By rule.'
            : '补充了 Conventional Commits 前缀与禁止 Co-Authored-By 约定。',
        },
      ],
      deletes: [
        {
          uri: `ello://bots/${botId}/memory/session-auth`,
          summary: isEn
            ? 'Archived expired token authentication draft entry.'
            : '归档已过期的 Token 鉴权草稿条目。',
        },
      ],
      skipped: [
        {
          uri: `ello://bots/${botId}/memory/no-mock-db`,
          reason_code: 'manual_maintenance',
          detail: 'frontmatter maintenance: manual',
        },
      ],
      memory_md_diff: baseDiff,
    },
  };
}
