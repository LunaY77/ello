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
  botHandle: string;
  activeRunCount: number;
  pendingInboxCount: number;
  submitting: boolean;
  error?: string | null;
  onCancel: () => void;
  onForceReset: () => void;
}

/**
 * C11：`POST /v1/bots/{bot_id}/home-session/reset` 返回 `409 HOME_SESSION_BUSY` 时的二次确认弹层。
 * 默认键盘焦点落于「取消」按钮防误触；确认按钮使用防抖动 loading 态触发 `force_stop: true`。
 */
export function ResetHomeChatDialog({
  open,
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
            @{botHandle} ·{' '}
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
