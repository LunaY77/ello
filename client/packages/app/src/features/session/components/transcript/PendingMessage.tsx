import { memo } from 'react';

import { UserMessage, type BubbleImage } from './UserMessage';

import { Breathing } from '@/components/status';
import { useShell } from '@/features/connection';
import { navigate } from '@/lib/navigation';
import { getShellState, type Outgoing } from '@/store/shell';

/**
 * 发出去、记录里还没出现的一条消息。状态：
 * - `sending`：请求还没回来；
 * - `queued`：外壳收下了（202），等运行把它交给模型；
 * - `failed`：没发出去，可以用同一个 client_id 重发；
 * - `rejected`：外壳拒绝（403、400、413），重发也不会成功，只能放弃；
 * - `dropped`：外壳收下了但没交给模型就结束了（例如模型来源出错），同一个 client_id 重发没用，只能放弃。
 */
export const PendingMessage = memo(function PendingMessage({
  item,
}: {
  item: Outgoing;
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
      footer={
        <Status
          item={item}
          onRetry={() =>
            void shell?.retry(item.clientId).then((session) => {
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
  failed: '没发出去',
  rejected: '发送被拒绝',
  dropped: '没被处理',
} as const;

function Status({ item, onRetry }: { item: Outgoing; onRetry(): void }) {
  const discard = () => getShellState().discardOutgoing(item.clientId);
  switch (item.status) {
    case 'sending':
      return (
        <span className="flex items-center gap-1.5">
          <Breathing />
          发送中
        </span>
      );
    case 'queued':
      return <span>已送达，等 Ello 读到</span>;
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
