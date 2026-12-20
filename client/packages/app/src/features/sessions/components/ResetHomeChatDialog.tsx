import { useRef } from 'react';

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

export interface ResetHomeChatDialogProps {
  open: boolean;
  /** Bot 纯展示名（零 `@` 前缀）。 */
  botName?: string;
  /** 兼容旧调用方的展示名字段（内部统一剥离前导 `@`）。 */
  botHandle?: string;
  activeRunCount: number;
  pendingInboxCount: number;
  submitting: boolean;
  error?: string | null;
  onCancel: () => void;
  onForceReset: () => void;
}

/**
 * `POST /v1/bots/{bot_id}/home-session/reset` 返回 `409 HOME_SESSION_BUSY` 时的二次确认弹层。
 * 默认键盘焦点落于「取消」按钮防误触；确认按钮使用防抖动 loading 态触发 `force_stop: true`。
 */
export function ResetHomeChatDialog({
  open,
  botName,
  botHandle,
  activeRunCount,
  pendingInboxCount,
  submitting,
  error = null,
  onCancel,
  onForceReset,
}: ResetHomeChatDialogProps) {
  const { t } = useI18n();
  const cancelRef = useRef<HTMLButtonElement>(null);
  const displayName = (botName ?? botHandle ?? '').trim().replace(/^@+/, '');

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !submitting) onCancel();
      }}
    >
      <DialogContent
        role="alertdialog"
        showCloseButton={false}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          cancelRef.current?.focus();
        }}
        className="max-w-[420px]"
      >
        <DialogHeader>
          <DialogTitle>{t('bot.freshHomeBusyTitle')}</DialogTitle>
          <DialogDescription>
            {displayName ? `${displayName} · ` : ''}
            {t('bot.freshHomeBusyBody', {
              runs: String(activeRunCount),
              approvals: String(pendingInboxCount),
            })}
          </DialogDescription>
        </DialogHeader>

        {error ? (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        ) : null}

        <DialogFooter>
          <Button
            ref={cancelRef}
            variant="outline"
            disabled={submitting}
            onClick={onCancel}
          >
            {t('common.cancel')}
          </Button>
          <Button
            variant="destructive"
            loading={submitting}
            onClick={onForceReset}
          >
            {t('bot.freshHomeForceConfirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
