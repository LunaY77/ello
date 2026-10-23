import { ChevronDown, Folder, FolderOpen } from 'lucide-react';

import { pillClass } from './ComposerPills';

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { baseName } from '@/utils/path';

/** 本机草稿的执行目录选择器：最近 5 个执行目录，以及“选择文件夹…”（桌面版）或“输入路径…”。 */
export function CwdPicker({
  cwd,
  recent,
  canPick,
  onSelect,
  onPick,
}: {
  cwd: string | null;
  recent: readonly string[];
  canPick: boolean;
  onSelect(cwd: string): void;
  onPick(): void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className={pillClass}
          aria-label={`执行目录：${cwd ?? '未选择'}`}
          title={cwd ?? undefined}
        >
          <Folder aria-hidden className="size-3" />
          <span className="truncate">
            {cwd ? baseName(cwd) : '选择执行目录'}
          </span>
          <ChevronDown aria-hidden className="size-3 opacity-60" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" side="top" className="w-72">
        <DropdownMenuLabel className="text-2xs text-muted-foreground">
          执行目录
        </DropdownMenuLabel>
        {recent.length === 0 && (
          <div className="px-2 py-1.5 text-sm text-muted-foreground">
            还没有最近使用的目录
          </div>
        )}
        {recent.map((path) => (
          <DropdownMenuItem
            key={path}
            onSelect={() => onSelect(path)}
            title={path}
          >
            <Folder aria-hidden />
            <span className="min-w-0 flex-1 truncate">{baseName(path)}</span>
            <span
              className="max-w-32 truncate text-2xs text-muted-foreground"
              dir="rtl"
            >
              {path}
            </span>
          </DropdownMenuItem>
        ))}
        <DropdownMenuSeparator />
        {canPick ? (
          <DropdownMenuItem onSelect={onPick}>
            <FolderOpen aria-hidden />
            选择文件夹…
          </DropdownMenuItem>
        ) : (
          // 没有系统目录选择（Web 版连到本机 daemon）：输入绝对路径。
          <DropdownMenuItem onSelect={onPick}>
            <FolderOpen aria-hidden />
            输入路径…
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
