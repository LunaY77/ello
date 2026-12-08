import { Check, Search } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import { botDisplayName } from '../model/workbench-sessions';

import { BotGroupFaces } from './BotGroupFaces';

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
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface BotGroupMembersDialogProps {
  open: boolean;
  mode: 'create' | 'edit';
  initialName: string;
  initialMemberIds: readonly string[];
  allBots: readonly Bot[];
  onOpenChange: (open: boolean) => void;
  onSave: (payload: { name: string; botIds: string[] }) => void;
  onRequestDelete?: () => void;
}

function sameIdSet(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false;
  const setB = new Set(b);
  return a.every((id) => setB.has(id));
}

/**
 * R3.5.5 居中模态 `Manage members` / `New group` 弹窗：
 * - 居中 `108px` 实时动态头像簇 `BotGroupFaces`；
 * - 居中大字号群名编辑槽；
 * - `Members` / `N picked`（`>10` 位 Bot 自动显示 `Filter bots`）；
 * - 卡片式 `role="checkbox"` 勾选行（28px 圆形头像 + 选中右下 14px 蓝底白勾角标 + 纯 Bot 名无 `@` + 单行截断人设摘要）；
 * - 底部左红字 `Delete group` 与右 `Cancel` / `Save`（未改动、群名为空或 `< 2` 位成员禁用并轻示原因）。
 */
export function BotGroupMembersDialog({
  open,
  mode,
  initialName,
  initialMemberIds,
  allBots,
  onOpenChange,
  onSave,
  onRequestDelete,
}: BotGroupMembersDialogProps) {
  const { t } = useI18n();
  const [name, setName] = useState(initialName);
  const [pickedIds, setPickedIds] = useState<string[]>([...initialMemberIds]);
  const [filter, setFilter] = useState('');

  useEffect(() => {
    if (open) {
      setName(initialName);
      setPickedIds([...initialMemberIds]);
      setFilter('');
    }
  }, [initialMemberIds, initialName, open]);

  const pickedSet = useMemo(() => new Set(pickedIds), [pickedIds]);

  const pickedBots = useMemo(() => {
    const map = new Map(allBots.map((b) => [b.id, b]));
    return pickedIds
      .map((id) => map.get(id))
      .filter((b): b is Bot => b !== undefined);
  }, [allBots, pickedIds]);

  const filteredBots = useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return allBots;
    return allBots.filter((bot) => {
      const hay =
        `${botDisplayName(bot)} ${bot.handle} ${bot.role}`.toLowerCase();
      return hay.includes(q);
    });
  }, [allBots, filter]);

  const trimmedName = name.trim();
  const isDirty =
    mode === 'create' ||
    trimmedName !== initialName.trim() ||
    !sameIdSet(pickedIds, initialMemberIds);

  const validationHint = !trimmedName
    ? t('group.needNameHint')
    : pickedIds.length < 2
      ? t('group.minMembersHint')
      : null;

  const canSave = isDirty && validationHint === null;

  const toggleBot = (botId: string) => {
    setPickedIds((prev) =>
      prev.includes(botId)
        ? prev.filter((id) => id !== botId)
        : [...prev, botId],
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[calc(100vh-32px)] w-[calc(100%-32px)] max-w-[416px] flex-col gap-0 rounded-[13px] border border-border bg-popover p-5 shadow-lg">
        <DialogHeader className="space-y-0.5 text-left">
          <DialogTitle className="text-[15.5px] font-semibold tracking-[-0.01em] text-foreground">
            {mode === 'create'
              ? t('group.newGroup')
              : t('group.manageMembersTitle')}
          </DialogTitle>
          <DialogDescription className="text-[12.5px] text-muted-foreground">
            {t('group.dialogSubtitle')}
          </DialogDescription>
        </DialogHeader>

        {/* 居中 108px 实时动态头像簇 */}
        <div className="my-2 flex h-[112px] shrink-0 items-center justify-center">
          <BotGroupFaces members={pickedBots} size={108} ringBg="popover" />
        </div>

        {/* 居中大字号群名编辑槽 */}
        <input
          type="text"
          value={name}
          aria-label={t('group.namePlaceholder')}
          placeholder={t('group.namePlaceholder')}
          onChange={(event) => {
            setName(event.target.value);
          }}
          className="mb-3 w-full border-b border-border bg-transparent px-2 pb-2.5 text-center text-[19px] font-semibold tracking-[-0.015em] text-foreground outline-none placeholder:text-muted-foreground/60 focus:border-ring"
        />

        {/* Members / N picked + >10 自动显示筛选框 */}
        <div className="mb-1.5 flex items-center justify-between text-[12px]">
          <span className="font-semibold text-foreground">
            {t('group.membersLabel')}
          </span>
          <span
            data-slot="picked-count"
            className="text-muted-foreground tabular-nums"
          >
            {t('group.pickedCount', { count: String(pickedIds.length) })}
          </span>
        </div>

        {allBots.length > 10 ? (
          <div className="mb-2 flex h-7 items-center gap-1.5 rounded-[7px] border border-border bg-background px-2 focus-within:border-ring">
            <Search
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <input
              type="text"
              value={filter}
              aria-label={t('group.filterBots')}
              placeholder={t('group.filterBots')}
              onChange={(event) => {
                setFilter(event.target.value);
              }}
              className="min-w-0 flex-1 bg-transparent text-[12px] text-foreground outline-none placeholder:text-muted-foreground"
            />
          </div>
        ) : null}

        {/* 卡片式 role="checkbox" 勾选行 */}
        <div
          role="group"
          aria-label={t('group.membersLabel')}
          className="flex max-h-[244px] min-h-[140px] flex-1 flex-col gap-1 overflow-y-auto pr-1"
        >
          {filteredBots.map((bot) => {
            const picked = pickedSet.has(bot.id);
            const displayName = botDisplayName(bot);
            return (
              <button
                key={bot.id}
                type="button"
                role="checkbox"
                aria-checked={picked}
                onClick={() => {
                  toggleBot(bot.id);
                }}
                className={cn(
                  'flex w-full items-center gap-2.5 rounded-[9px] border px-2.5 py-[7px] text-left transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                  picked
                    ? 'border-border bg-foreground/[0.035]'
                    : 'border-transparent bg-transparent hover:bg-accent/50',
                )}
              >
                <span className="relative size-7 shrink-0">
                  <BotAvatar
                    icon={bot.icon}
                    color={bot.color}
                    avatar={bot.avatar_ref}
                    name={displayName}
                    size="sm"
                    className="size-7 rounded-full"
                  />
                  {picked ? (
                    <span
                      aria-hidden="true"
                      data-slot="member-picked-check"
                      className="absolute -right-[3px] -bottom-[3px] grid size-[14px] place-items-center rounded-full bg-[var(--running)] text-white shadow-[0_0_0_2px_var(--popover)]"
                    >
                      <Check className="size-[9px] stroke-[3]" />
                    </span>
                  ) : null}
                </span>

                <span className="flex min-w-0 flex-1 flex-col gap-[1px]">
                  <span className="truncate text-[13px] leading-[1.3] font-medium text-foreground">
                    {displayName}
                  </span>
                  {bot.role ? (
                    <span className="truncate text-[11.5px] leading-[1.3] text-muted-foreground">
                      {bot.role}
                    </span>
                  ) : null}
                </span>
              </button>
            );
          })}
        </div>

        {/* 轻示校验原因 */}
        {validationHint ? (
          <p
            data-slot="group-validation-hint"
            className="mt-2 text-[11.5px] text-muted-foreground"
          >
            {validationHint}
          </p>
        ) : null}

        {/* 底部动作条：左红字 Delete group，右 Cancel / Save */}
        <DialogFooter className="mt-3 flex-row items-center justify-between border-t border-border/60 pt-3 sm:justify-between">
          <div>
            {mode === 'edit' && onRequestDelete ? (
              <button
                type="button"
                onClick={onRequestDelete}
                className="inline-flex h-[30px] items-center rounded-[7px] px-2.5 text-[12.5px] font-medium text-destructive transition-colors hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
              >
                {t('group.deleteButton')}
              </button>
            ) : null}
          </div>

          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!canSave}
              onClick={() => {
                if (!canSave) return;
                onSave({ name: trimmedName, botIds: pickedIds });
              }}
            >
              {t('common.save')}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export interface DeleteGroupDialogProps {
  open: boolean;
  groupName: string;
  onCancel: () => void;
  onConfirm: () => void;
}

/** 二次确认删除群聊房间弹窗（默认聚焦取消，仅删群聊房间，绝不删除任何 Bot）。 */
export function DeleteGroupDialog({
  open,
  groupName,
  onCancel,
  onConfirm,
}: DeleteGroupDialogProps) {
  const { t } = useI18n();
  const cancelRef = useRef<HTMLButtonElement>(null);

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onCancel();
      }}
    >
      <DialogContent
        role="alertdialog"
        showCloseButton={false}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          cancelRef.current?.focus();
        }}
        className="max-w-sm rounded-[12px] p-5"
      >
        <DialogHeader>
          <DialogTitle>{t('group.deleteConfirmTitle')}</DialogTitle>
          <DialogDescription>
            {t('group.deleteConfirmBody', { name: groupName })}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter className="mt-4">
          <Button
            ref={cancelRef}
            type="button"
            variant="outline"
            size="sm"
            onClick={onCancel}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant="destructive"
            size="sm"
            onClick={onConfirm}
          >
            {t('group.deleteButton')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
