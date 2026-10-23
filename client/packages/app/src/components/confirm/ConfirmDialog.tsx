import { useConfirmStore } from './confirm-store';

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { buttonVariants } from '@/components/ui/button';

/** 确认对话框：只给不可逆或会离开当前会话的操作。初始焦点在“取消”，误按 ↩ 不执行。 */
export function ConfirmDialog({ onClose }: { onClose?(): void }) {
  const request = useConfirmStore((state) => state.request);
  const settle = (value: boolean) => {
    request?.resolve(value);
    useConfirmStore.setState({ request: null });
    onClose?.();
  };
  return (
    <AlertDialog
      open={request !== null}
      onOpenChange={(open) => !open && settle(false)}
    >
      {request && (
        <AlertDialogContent
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            (event.currentTarget as HTMLElement)
              .querySelector<HTMLElement>('[data-confirm-cancel]')
              ?.focus();
          }}
        >
          <AlertDialogHeader>
            <AlertDialogTitle>{request.title}</AlertDialogTitle>
            <AlertDialogDescription>{request.body}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel
              data-confirm-cancel
              onClick={() => settle(false)}
            >
              取消
            </AlertDialogCancel>
            <AlertDialogAction
              className={
                request.destructive
                  ? buttonVariants({ variant: 'destructive' })
                  : undefined
              }
              onClick={() => settle(true)}
            >
              {request.confirmLabel}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      )}
    </AlertDialog>
  );
}
