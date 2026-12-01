import {
  FileCode2,
  ImageIcon,
  Link2,
  MessageSquareText,
  Plus,
  Terminal,
  X,
} from 'lucide-react';

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkspaceFile } from '@/lib/api';
import { fileBaseName, stripTokenTriggerPrefix } from '@/lib/composer';
import type { ComposerChip } from '@/store/ui';

export { PermissionSegmentedControl } from './PermissionSegmentedControl';

export type SlashCommand = '/compact' | '/review' | '/plan';

/** 输入区底部 `+` 菜单：引用文件（插入行内原子块）、上传图片、网页链接与斜杠命令。 */
export function AttachMenu({
  files,
  onAddFile,
  onUploadImage,
  onAddLink,
  onCommand,
}: {
  files: Record<string, WorkspaceFile>;
  onAddFile: (path: string) => void;
  onUploadImage: () => void;
  onAddLink: () => void;
  onCommand: (cmd: SlashCommand) => void;
}) {
  const { t } = useI18n();
  const filePaths = Object.keys(files);

  return (
    <DropdownMenu>
      <Tooltip>
        <TooltipTrigger asChild>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={t('composer.addContext')}
              className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Plus aria-hidden className="size-4" />
            </button>
          </DropdownMenuTrigger>
        </TooltipTrigger>
        <TooltipContent>{t('composer.addContext')}</TooltipContent>
      </Tooltip>
      <DropdownMenuContent side="top" align="start" className="w-52">
        <DropdownMenuSub>
          <DropdownMenuSubTrigger>
            <FileCode2 aria-hidden className="size-4" />
            <span>{t('composer.refFile')}</span>
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent className="max-h-64 w-72 overflow-y-auto">
            {filePaths.length === 0 ? (
              <DropdownMenuItem disabled>
                {t('panel.noResults')}
              </DropdownMenuItem>
            ) : (
              filePaths.map((path) => (
                <DropdownMenuItem
                  key={path}
                  onSelect={() => {
                    onAddFile(path);
                  }}
                >
                  <FileCode2 aria-hidden className="size-3.5 shrink-0" />
                  <div className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate font-mono text-xs">
                      {fileBaseName(path)}
                    </span>
                    <span className="truncate text-2xs text-muted-foreground">
                      {path}
                    </span>
                  </div>
                </DropdownMenuItem>
              ))
            )}
          </DropdownMenuSubContent>
        </DropdownMenuSub>

        <DropdownMenuItem
          onSelect={() => {
            onUploadImage();
          }}
        >
          <ImageIcon aria-hidden className="size-4" />
          <span>{t('composer.uploadImg')}</span>
        </DropdownMenuItem>

        <DropdownMenuItem
          onSelect={() => {
            onAddLink();
          }}
        >
          <Link2 aria-hidden className="size-4" />
          <span>{t('composer.webLink')}</span>
        </DropdownMenuItem>

        <DropdownMenuSeparator />

        <DropdownMenuSub>
          <DropdownMenuSubTrigger>
            <Terminal aria-hidden className="size-4" />
            <span>{t('composer.commands')}</span>
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent className="w-60">
            <DropdownMenuItem
              onSelect={() => {
                onCommand('/compact');
              }}
            >
              <div className="flex min-w-0 flex-col">
                <span className="font-mono text-xs">/compact</span>
                <span className="text-2xs text-muted-foreground">
                  {t('composer.cmdCompact')}
                </span>
              </div>
            </DropdownMenuItem>
            <DropdownMenuItem
              onSelect={() => {
                onCommand('/review');
              }}
            >
              <div className="flex min-w-0 flex-col">
                <span className="font-mono text-xs">/review</span>
                <span className="text-2xs text-muted-foreground">
                  {t('composer.cmdReview')}
                </span>
              </div>
            </DropdownMenuItem>
            <DropdownMenuItem
              onSelect={() => {
                onCommand('/plan');
              }}
            >
              <div className="flex min-w-0 flex-col">
                <span className="font-mono text-xs">/plan</span>
                <span className="text-2xs text-muted-foreground">
                  {t('composer.cmdPlan')}
                </span>
              </div>
            </DropdownMenuItem>
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** 外部引用的非 Bot 上下文芯片（代码行选区、网页链接、评审备注）；Bot 提及一律在编辑器内联混排。 */
export function ReferenceChip({
  chip,
  onRemove,
}: {
  chip: Exclude<ComposerChip, { type: 'bot' }>;
  onRemove: () => void;
}) {
  const { t } = useI18n();
  const icon =
    chip.type === 'image' ? (
      <ImageIcon
        aria-hidden
        className="size-3 shrink-0 text-muted-foreground"
      />
    ) : chip.type === 'link' ? (
      <Link2 aria-hidden className="size-3 shrink-0 text-muted-foreground" />
    ) : chip.type === 'note' ? (
      <MessageSquareText
        aria-hidden
        className="size-3 shrink-0 text-muted-foreground"
      />
    ) : (
      <FileCode2
        aria-hidden
        className="size-3 shrink-0 text-muted-foreground"
      />
    );

  const displayLabel =
    chip.type === 'link' ? chip.label : stripTokenTriggerPrefix(chip.label);

  return (
    <span className="inline-flex h-6 max-w-[220px] items-center gap-1 rounded-md border border-border bg-secondary px-2 text-xs text-foreground">
      {icon}
      <span className="truncate font-mono text-2xs">{displayLabel}</span>
      <button
        type="button"
        aria-label={`${t('composer.removeChip')} ${displayLabel}`}
        onClick={onRemove}
        className="-mr-0.5 flex size-4 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <X aria-hidden className="size-3" />
      </button>
    </span>
  );
}
