import { memo } from 'react';

import { UserMessage, type BubbleImage } from './UserMessage';

import { Breathing } from '@/components/status';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { LocalizedText } from '@/lib/i18n';
import { navigate } from '@/lib/navigation';
import { getConnectionActions, type Outgoing } from '@/store/connection';

/**
 * 发出去、记录里还没出现的一条消息。状态：
 * - `sending`：请求还没回来；
 * - `queued`：服务收下了（202），等任务把它交给模型；
 * - `failed`：可重试发送失败（`error.retryable !== false` 或网络异常），可以用同一个 client_id 重发；
 * - `rejected`：不可重试拒绝（`error.retryable === false`），重发也不会成功，只能放弃；
 * - `dropped`：服务收下了但没交给模型就结束了（例如模型配置出错）。同一个 client_id 重发会被当成重复消息，
 *   所以“重新发送”换一个新的 client_id 当作新消息发出，原来那条移除；也可以放弃。
 */
export const PendingMessage = memo(function PendingMessage({
  item,
  browserCommentsOpen,
  onBrowserCommentsOpenChange,
}: {
  item: Outgoing;
  browserCommentsOpen?: boolean;
  onBrowserCommentsOpenChange?: (open: boolean) => void;
}) {
  const shell = useShell();
  const images: BubbleImage[] = item.attachments
    .filter((attachment) => attachment.kind === 'image')
    .map((attachment) => ({ kind: 'local', url: attachment.url }));
  const files = item.attachments
    .filter((attachment) => attachment.kind === 'file')
    .map((attachment) => attachment.name);
  return (
    <UserMessage
      text={item.text}
      images={images}
      files={files}
      pending={item.status === 'sending' || item.status === 'queued'}
      browserCommentsOpen={browserCommentsOpen}
      onBrowserCommentsOpenChange={onBrowserCommentsOpenChange}
      footer={
        <Status
          item={item}
          onResend={() => {
            void shell?.resendDropped(item.clientId);
          }}
          onRetry={() =>
            void shell?.retryOutgoing(item.clientId).then(({ session }) => {
              // 新会话的第一句重发成功：打开新建的会话。
              if (session && item.sessionId === null)
                navigate(session.id, true);
            })
          }
        />
      }
    />
  );
});

const STATUS_TEXT: Record<'failed' | 'rejected' | 'dropped', LocalizedText> = {
  failed: { zh: '发送失败', en: 'Failed to send' },
  rejected: { zh: '发送被拒绝', en: 'Message rejected' },
  dropped: { zh: '未处理', en: 'Not processed' },
};

function Status({
  item,
  onRetry,
  onResend,
}: {
  item: Outgoing;
  onRetry: () => void;
  onResend: () => void;
}) {
  const { pick } = useI18n();
  const discard = () => {
    getConnectionActions().discardOutgoing(item.clientId);
  };
  switch (item.status) {
    case 'sending':
      return (
        <span className="flex items-center gap-1.5">
          <Breathing />
          {pick({ zh: '发送中', en: 'Sending' })}
        </span>
      );
    case 'queued':
      return (
        <span>
          {pick({
            zh: '已送达，等待处理',
            en: 'Delivered, awaiting processing',
          })}
        </span>
      );
    case 'failed':
    case 'rejected':
    case 'dropped': {
      const canRetry =
        item.status === 'failed' && item.error?.retryable !== false;
      const statusLabel = pick(
        STATUS_TEXT[
          item.status === 'failed' && !canRetry ? 'rejected' : item.status
        ],
      );
      return (
        <span role="alert" className="flex items-center gap-2 text-destructive">
          <span>
            {item.error
              ? pick({
                  zh: `${statusLabel}：${item.error.text}`,
                  en: `${statusLabel}: ${item.error.text}`,
                })
              : statusLabel}
          </span>
          {canRetry && (
            <button
              type="button"
              onClick={onRetry}
              className="whitespace-nowrap text-foreground underline underline-offset-2"
            >
              {pick({ zh: '重发', en: 'Retry' })}
            </button>
          )}
          {item.status === 'dropped' && (
            <button
              type="button"
              onClick={onResend}
              className="whitespace-nowrap text-foreground underline underline-offset-2"
            >
              {pick({ zh: '重新发送', en: 'Resend' })}
            </button>
          )}
          <button
            type="button"
            onClick={discard}
            className="whitespace-nowrap text-muted-foreground underline underline-offset-2 hover:text-foreground"
          >
            {pick({ zh: '放弃', en: 'Discard' })}
          </button>
        </span>
      );
    }
  }
}
