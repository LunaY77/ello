import { memo } from 'react';

import type { Hunk } from '../../model/diff';

import {
  DiffStats,
  PierreDiffViewer,
  type DiffViewMode,
} from '@/components/diff';

/**
 * 会话内嵌 Diff 视图（基于 `@pierre/diffs` 统一适配层）：
 * - 生产环境自动接入共享 Shiki Worker Pool 异步语法高亮、大 Diff 虚拟化、Unified/Split 视图切换与词级差异高亮；
 * - Light / Dark 双主题实时同步 Ello 设计 Token，在 jsdom / 无 Worker / 异常环境下安全降级零报错。
 */
export const DiffView = memo(function DiffView({
  path,
  hunks,
  compact = false,
  defaultDiffStyle = 'unified',
}: {
  path: string;
  hunks: readonly Hunk[];
  /** 内嵌在 ChangedFilesCard 行内展开时隐藏重复的顶部文件路径条。 */
  compact?: boolean;
  /** 初始 Diff 展示布局（默认 `'unified'`，支持切换 `'split'`）。 */
  defaultDiffStyle?: DiffViewMode;
}) {
  return (
    <PierreDiffViewer
      path={path}
      hunks={hunks}
      compact={compact}
      defaultDiffStyle={defaultDiffStyle}
      showViewModeToggle={!compact}
    />
  );
});

export { DiffStats };
