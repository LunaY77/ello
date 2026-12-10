import { memo } from 'react';

import { UserMessage, type BubbleImage } from './UserMessage';

import { Breathing } from '@/components/status';
import { useShell } from '@/features/connection';
import { navigate } from '@/lib/navigation';
import { getConnectionActions, type Outgoing } from '@/store/connection';

/**
 * 发出去、记录里还没出现的一条消息。状态：
 * - `sending`：请求还没回来；
 * - `queued`：服务收下了（202），等任务把它交给模型；
 * - `failed`：发送失败，可以用同一个 client_id 重发；
 * - `rejected`：服务拒绝（403、400、413），重发也不会成功，只能放弃；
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

const STATUS_TEXT = {
  failed: '发送失败',
  rejected: '发送被拒绝',
  dropped: '未处理',
} as const;

function Status({
  item,
  onRetry,
  onResend,
}: {
  item: Outgoing;
  onRetry: () => void;
  onResend: () => void;
}) {
  const discard = () => {
    getConnectionActions().discardOutgoing(item.clientId);
  };
  switch (item.status) {
    case 'sending':
      return (
        <span className="flex items-center gap-1.5">
          <Breathing />
          发送中
        </span>
      );
    case 'queued':
      return <span>已送达，等待处理</span>;
    case 'failed':
    case 'rejected':
    case 'dropped':
      return (
        <span role="alert" className="flex items-center gap-2 text-destructive">
          <span>
            {STATUS_TEXT[item.status]}
            {item.error ? `：${item.error.text}` : ''}
          </span>
          {item.status === 'failed' && (
            <button
              type="button"
              onClick={onRetry}
              className="text-foreground underline underline-offset-2"
            >
              重发
            </button>
          )}
          {item.status === 'dropped' && (
            <button
              type="button"
              onClick={onResend}
              className="text-foreground underline underline-offset-2"
            >
              重新发送
            </button>
          )}
          <button
            type="button"
            onClick={discard}
            className="text-muted-foreground underline underline-offset-2 hover:text-foreground"
          >
            放弃
          </button>
        </span>
      );
  }
}
