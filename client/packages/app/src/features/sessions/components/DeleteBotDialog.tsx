import { AlertTriangle, Loader2 } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';

import { botDisplayName } from '../model/workbench-sessions';

import { SESSIONS_COPY } from './sessions-copy';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Label } from '@/components/ui/label';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';

const ORPHAN_DELETE_VALUE = '__orphan__';

export interface DeleteBotDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot: Bot | null;
  allBots: readonly Bot[];
  ownedWorktreeCount: number;
  /** 历史兼容保留；当前生命周期统一为单一 `paused` 与彻底删除（取消无恢复路径的软归档态）。 */
  onArchive?: (botId: string) => Promise<void>;
  /** 执行彻底删除：`reassignToBotId` 非空时移交资产，为空字符串时执行归档历史会话的独立硬删（`allow_orphan_archive=true`）。 */
  onHardDelete: (botId: string, reassignToBotId: string) => Promise<void>;
}

/**
 * 单步彻底删除 Bot 确认弹窗：
 * - 移除无恢复入口的半成品软归档选项（日常停用统一走「暂停 Bot」）；
 * - 存在其他未归档 Bot 时默认预选首个目标接收资产移交，也允许切换为不移交直接归档历史会话；
 * - 当工作区仅剩最后 1 个 Bot（无其他移交候选）时，允许直接执行 `allow_orphan_archive=true` 安全彻底删除；
 * - 打开时默认将键盘焦点落在「取消」按钮上防误触。
 */
export function DeleteBotDialog({
  open,
  onOpenChange,
  bot,
  allBots,
  ownedWorktreeCount,
  onHardDelete,
}: DeleteBotDialogProps) {
  const { t, pick } = useI18n();
  const reassignId = `${useId()}-reassign`;
  const [selectedTarget, setSelectedTarget] = useState<string>('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);

  const candidates = useMemo(
    () =>
      bot
        ? allBots.filter((item) => item.id !== bot.id && !item.archived_at)
        : [],
    [allBots, bot],
  );

  useEffect(() => {
    if (!open) return;
    setSelectedTarget(candidates[0]?.id ?? ORPHAN_DELETE_VALUE);
    setError(null);
  }, [open, candidates]);

  if (!bot) return null;

  const displayName = botDisplayName(bot);
  const effectiveReassignId =
    candidates.length > 0 && selectedTarget !== ORPHAN_DELETE_VALUE
      ? selectedTarget
      : '';
  const reassignTarget = candidates.find((c) => c.id === effectiveReassignId);

  const titleText = pick(SESSIONS_COPY.deleteTitle(displayName));
  const descriptionText =
    candidates.length === 0
      ? pick(SESSIONS_COPY.deleteSingleBotDesc(displayName))
      : effectiveReassignId
        ? pick(
            SESSIONS_COPY.deleteReassignDesc(displayName, ownedWorktreeCount),
          )
        : pick(SESSIONS_COPY.deleteOrphanDesc(displayName));

  const handleConfirm = async () => {
    if (submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await onHardDelete(bot.id, effectiveReassignId);
      onOpenChange(false);
    } catch (reason: unknown) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!submitting) {
          onOpenChange(next);
        }
      }}
    >
      <DialogContent
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          cancelRef.current?.focus();
        }}
        className="grid-cols-[minmax(0,1fr)] overflow-hidden sm:max-w-[460px]"
      >
        <DialogHeader className="min-w-0">
          <DialogTitle
            title={titleText}
            className="flex min-w-0 items-center gap-2 pr-6 text-base"
          >
            <AlertTriangle
              aria-hidden
              className="size-4 shrink-0 text-destructive"
            />
            <span className="min-w-0 flex-1 truncate">{titleText}</span>
          </DialogTitle>
          <DialogDescription className="min-w-0 break-words">
            {descriptionText}
          </DialogDescription>
        </DialogHeader>

        <div className="grid min-w-0 gap-3">
          <div className="flex min-w-0 items-center gap-3 rounded-lg border border-border bg-card px-3.5 py-2.5">
            <BotAvatar
              botId={bot.id}
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              name={displayName}
              size="md"
            />
            <div className="min-w-0 flex-1">
              <div className="truncate font-sans text-sm font-medium text-foreground">
                {displayName}
              </div>
              {bot.role.trim() &&
              bot.role.trim().toLowerCase() !== displayName.toLowerCase() ? (
                <div className="truncate text-xs text-muted-foreground">
                  {bot.role}
                </div>
              ) : null}
            </div>
            {reassignTarget ? (
              <span className="shrink-0 font-sans text-xs text-muted-foreground">
                → {botDisplayName(reassignTarget)}
              </span>
            ) : null}
          </div>

          {candidates.length > 0 ? (
            <div className="grid min-w-0 gap-1.5 rounded-lg border border-border bg-muted/40 p-3">
              <Label htmlFor={reassignId} className="text-xs">
                {pick(SESSIONS_COPY.deleteReassignLabel)}
              </Label>
              <select
                id={reassignId}
                value={selectedTarget}
                disabled={submitting}
                onChange={(event) => {
                  setSelectedTarget(event.target.value);
                }}
                className="h-8 w-full rounded-md border border-border bg-background px-2.5 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {candidates.map((item) => {
                  const candidateName = botDisplayName(item);
                  const roleSuffix =
                    item.role.trim() &&
                    item.role.trim().toLowerCase() !==
                      candidateName.toLowerCase()
                      ? ` (${item.role.trim()})`
                      : '';
                  return (
                    <option key={item.id} value={item.id}>
                      {candidateName}
                      {roleSuffix}
                    </option>
                  );
                })}
                <option value={ORPHAN_DELETE_VALUE}>
                  {pick(SESSIONS_COPY.deleteOrphanOption)}
                </option>
              </select>
            </div>
          ) : null}
        </div>

        {error ? (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        ) : null}

        <DialogFooter>
          <Button
            ref={cancelRef}
            type="button"
            variant="outline"
            disabled={submitting}
            onClick={() => {
              onOpenChange(false);
            }}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={submitting}
            onClick={() => {
              void handleConfirm();
            }}
          >
            {submitting ? (
              <Loader2 aria-hidden className="size-3.5 animate-spin" />
            ) : null}
            <span>
              {effectiveReassignId
                ? pick(SESSIONS_COPY.deleteConfirmReassign)
                : pick(SESSIONS_COPY.deleteConfirmOrphan)}
            </span>
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
