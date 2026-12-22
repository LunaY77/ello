import { useRef, useState } from 'react';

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
import { describeError } from '@/lib/errors';

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  /** 确认按钮上的字，例如“取消这次运行”。 */
  confirmLabel: string;
  /** 破坏性的操作用红色按钮。 */
  destructive?: boolean;
  /** 执行操作；抛错时留在对话框里显示原因。 */
  onConfirm: () => Promise<void>;
}

/** 二次确认：说明会发生什么，确认键写明动作；失败时对话框不关，显示服务返回的原因。 */
export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel,
  destructive = false,
  onConfirm,
}: Props) {
  const { locale, pick } = useI18n();
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const [error, setError] = useState<string | null>(null);
  const change = (value: boolean) => {
    if (busyRef.current) return;
    setError(null);
    onOpenChange(value);
  };
  const confirm = async () => {
    if (busyRef.current) return;
    busyRef.current = true;
    setBusy(true);
    setError(null);
    try {
      await onConfirm();
      onOpenChange(false);
    } catch (reason) {
      setError(describeError(reason, locale).text);
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent
        showCloseButton={false}
        className="max-w-[calc(420rem/14)]"
      >
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <DialogFooter>
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => {
              change(false);
            }}
          >
            {pick({ zh: '取消', en: 'Cancel' })}
          </Button>
          <Button
            variant={destructive ? 'destructive' : 'default'}
            disabled={busy}
            onClick={() => void confirm()}
          >
            {confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
