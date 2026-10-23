import { useAnnounceStore } from './announce-store';

/** 视觉隐藏的全局 `aria-live` 状态区。 */
export function Announcer() {
  const { message, id } = useAnnounceStore();
  return (
    <div aria-live="polite" role="status" className="sr-only">
      <span key={id}>{message}</span>
    </div>
  );
}
