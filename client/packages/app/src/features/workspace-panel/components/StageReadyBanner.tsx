import { ArrowUpRight, X } from 'lucide-react';
import { useEffect, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { navigateBot } from '@/lib/navigation';
import {
  useStageReadyNotice,
  useWorkbenchActions,
  type StageReadyNotice,
} from '@/store/workbench';

const AUTO_DISMISS_MS = 8_000;

export interface StageReadyBannerProps {
  /** Storybook / 单测注入，跳过全局 Store。 */
  noticeOverride?: StageReadyNotice | null;
  onJumpOverride?: (notice: StageReadyNotice) => void;
  onDismissOverride?: () => void;
}

/**
 * 跨 Space 后台铺场就绪轻横幅（焦点礼仪）：
 * 当非当前激活的 Bot Space 在后台完成铺场时，绝不强切用户窗口，
 * 仅在顶部浮出克制单色提示条，点击一键切过去直看已铺好的右分屏画面。
 */
export function StageReadyBanner({
  noticeOverride,
  onJumpOverride,
  onDismissOverride,
}: StageReadyBannerProps) {
  const { pick } = useI18n();
  const storeNotice = useStageReadyNotice();
  const wbActions = useWorkbenchActions();
  const [hovered, setHovered] = useState(false);

  const notice = noticeOverride !== undefined ? noticeOverride : storeNotice;

  useEffect(() => {
    if (!notice || hovered || noticeOverride !== undefined) return;
    const timer = window.setTimeout(() => {
      wbActions.dismissStageReadyNotice(notice.id);
    }, AUTO_DISMISS_MS);
    return () => {
      window.clearTimeout(timer);
    };
  }, [hovered, notice, noticeOverride, wbActions]);

  if (!notice) return null;

  const cleanBotName = notice.botName.replace(/^@+/, '');

  const handleJump = () => {
    if (onJumpOverride) {
      onJumpOverride(notice);
      return;
    }
    const jumped = wbActions.jumpToStageReadyNotice();
    if (jumped) {
      navigateBot(jumped.botId);
    }
  };

  const handleDismiss = () => {
    if (onDismissOverride) {
      onDismissOverride();
      return;
    }
    wbActions.dismissStageReadyNotice(notice.id);
  };

  return (
    <div
      role="status"
      aria-live="polite"
      data-testid="stage-ready-banner"
      onMouseEnter={() => {
        setHovered(true);
      }}
      onMouseLeave={() => {
        setHovered(false);
      }}
      className="flex h-8 shrink-0 items-center justify-between gap-3 border-b border-border bg-card px-3 text-xs text-foreground"
    >
      <div className="flex min-w-0 items-center gap-2">
        <span
          aria-hidden
          className="size-1.5 shrink-0 rounded-full bg-success"
        />
        <span className="truncate">
          <strong className="font-medium">{cleanBotName}</strong>{' '}
          <span className="text-muted-foreground">
            {notice.summary ||
              pick({
                zh: `已准备好「${notice.targetLabel}」`,
                en: `staged "${notice.targetLabel}"`,
              })}
          </span>
        </span>
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        <Button
          type="button"
          variant="secondary"
          size="xs"
          data-testid="stage-ready-jump"
          onClick={handleJump}
        >
          <span>{pick({ zh: '切过去查看', en: 'Open now' })}</span>
          <ArrowUpRight aria-hidden className="ml-0.5 size-3" />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={pick({ zh: '关闭提示', en: 'Dismiss notice' })}
          onClick={handleDismiss}
        >
          <X className="size-3.5" />
        </Button>
      </div>
    </div>
  );
}
