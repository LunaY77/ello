import {
  Check,
  ChevronDown,
  FileCode2,
  ImageIcon,
  Link2,
  MessageSquareText,
  Plus,
  Shield,
  Terminal,
  X,
} from 'lucide-react';

import { baseName } from '../../model/session-meta';

import { BotAvatar } from '@/components/bot-avatar';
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
import type {
  SessionPermissionMode,
  WorkbenchBot,
  WorkspaceFile,
} from '@/lib/api';
import type { ComposerChip } from '@/store/ui';

const PERM_LABELS: Record<SessionPermissionMode, string> = {
  ask: 'Ask',
  default: 'Default',
  turbo: 'Turbo',
};

const PERM_OPTIONS: readonly {
  id: SessionPermissionMode;
  descKey: 'composer.permAsk' | 'composer.permDefault' | 'composer.permTurbo';
}[] = [
  { id: 'ask', descKey: 'composer.permAsk' },
  { id: 'default', descKey: 'composer.permDefault' },
  { id: 'turbo', descKey: 'composer.permTurbo' },
];

export type SlashCommand = '/compact' | '/review' | '/plan';

/** 输入区底部 `+` 菜单：引用文件、上传图片、网页链接与斜杠命令。 */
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
  const { locale, t } = useI18n();
  const filePaths = Object.keys(files);

  return (
    <DropdownMenu>
      <Tooltip>
        <TooltipTrigger asChild>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={t('composer.addContext')}
              className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
                      {baseName(path)}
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
                  {t('ctx.compact')}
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
                  {locale === 'en' ? 'Review current changes' : '评审当前变更'}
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
                  {locale === 'en' ? 'Plan before editing' : '先规划再动手'}
                </span>
              </div>
            </DropdownMenuItem>
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** 权限模式下拉菜单（Ask / Default / Turbo）。 */
export function PermissionMenu({
  perm,
  disabled = false,
  onChange,
}: {
  perm: SessionPermissionMode;
  disabled?: boolean;
  onChange: (next: SessionPermissionMode) => void;
}) {
  const { t } = useI18n();

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          aria-label={`${t('composer.perm')}: ${PERM_LABELS[perm]}`}
          className="inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50"
        >
          <Shield aria-hidden className="size-3.5 shrink-0" />
          <span className="font-medium text-foreground">
            {PERM_LABELS[perm]}
          </span>
          <ChevronDown aria-hidden className="size-3 shrink-0" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="end" className="w-60">
        {PERM_OPTIONS.map((option) => {
          const selected = perm === option.id;
          return (
            <DropdownMenuItem
              key={option.id}
              onSelect={() => {
                onChange(option.id);
              }}
              className="flex items-start justify-between gap-2 py-2"
            >
              <div className="flex min-w-0 flex-col">
                <span className="text-xs font-medium">
                  {PERM_LABELS[option.id]}
                </span>
                <span className="text-2xs text-muted-foreground">
                  {t(option.descKey)}
                </span>
              </div>
              {selected && (
                <Check
                  aria-hidden
                  className="mt-0.5 size-3.5 shrink-0 text-primary"
                />
              )}
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** 顶部引用芯片（文件、图片、链接、备注、Bot）。 */
export function ReferenceChip({
  chip,
  bot,
  onRemove,
}: {
  chip: ComposerChip;
  bot?: WorkbenchBot | null;
  onRemove: () => void;
}) {
  const { t } = useI18n();
  const icon =
    chip.type === 'bot' && bot ? (
      <BotAvatar
        icon={bot.icon}
        color={bot.color}
        avatar={bot.avatar}
        size="xs"
      />
    ) : chip.type === 'image' ? (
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

  return (
    <span className="inline-flex h-6 max-w-[220px] items-center gap-1 rounded-full border border-border bg-secondary px-2 text-xs text-foreground">
      {icon}
      <span className="truncate font-mono text-2xs">{chip.label}</span>
      <button
        type="button"
        aria-label={`${t('composer.removeChip')} ${chip.label}`}
        onClick={onRemove}
        className="-mr-0.5 flex size-4 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <X aria-hidden className="size-3" />
      </button>
    </span>
  );
}
