import { Globe, Pencil, Trash2 } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';

import { ImageLightboxModal } from '@/components/image-lightbox/ImageLightboxModal';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { groupBrowserCommentsBySite } from '@/lib/desktop';

export interface BrowserCommentCardItem {
  id: string;
  url: string;
  pageTitle: string;
  faviconUrl?: string;
  cssSelector: string;
  textSnippet: string;
  comment: string;
  screenshotUrl?: string | null;
}

export interface BrowserCommentsPopoverProps {
  items: readonly BrowserCommentCardItem[];
  trigger: ReactNode;
  readOnly?: boolean;
  defaultOpen?: boolean;
  /** 可选受控开关态（用于跨 PendingMessage -> 持久化 StepView 交接时保持 Popover 不意外关闭）。 */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  align?: 'start' | 'center' | 'end';
  onJumpToSite: (url: string) => void;
  onEdit?: (item: BrowserCommentCardItem) => void;
  onDelete?: (id: string) => void;
  onClearAll?: () => void;
  /** 可选自定义图片节点渲染器（供已发送气泡按 `record` ref 懒加载图片并触发 Lightbox）。 */
  renderPreviewImage?: (
    item: BrowserCommentCardItem,
    openLightbox: (src: string, title: string) => void,
  ) => ReactNode;
}

function SiteFavicon({ src }: { src?: string }) {
  const [failed, setFailed] = useState(false);
  if (!src || failed) {
    return (
      <Globe
        aria-hidden
        className="size-4 shrink-0 text-muted-foreground"
        data-testid="site-favicon-fallback"
      />
    );
  }
  return (
    <img
      src={src}
      alt=""
      onError={() => {
        setFailed(true);
      }}
      className="size-4 shrink-0 rounded-sm object-contain"
    />
  );
}

/**
 * Antigravity 风格按网站隔离分组的网页元素批注 Popover：
 * - 支持可编辑态（Composer 顶部：hover 显示 Edit / Delete，点击 Edit 跳转页面并高亮右侧 Pin 浮窗）
 * - 支持只读态（已发送 UserMessage 气泡：隐藏 Edit / Delete，保留站点跳转与图片 Lightbox 放大）
 */
export function BrowserCommentsPopover({
  items,
  trigger,
  readOnly = false,
  defaultOpen = false,
  open: controlledOpen,
  onOpenChange,
  align = 'start',
  onJumpToSite,
  onEdit,
  onDelete,
  onClearAll,
  renderPreviewImage,
}: BrowserCommentsPopoverProps) {
  const { t } = useI18n();
  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen);
  const isControlled = controlledOpen !== undefined;
  const open = isControlled ? controlledOpen : uncontrolledOpen;
  const handleOpenChange = (next: boolean) => {
    if (!isControlled) {
      setUncontrolledOpen(next);
    }
    onOpenChange?.(next);
  };
  const [lightbox, setLightbox] = useState<{
    src: string;
    title: string;
  } | null>(null);

  const groups = useMemo(() => groupBrowserCommentsBySite(items), [items]);

  if (items.length === 0) return null;

  const openLightbox = (src: string, title: string) => {
    setLightbox({ src, title });
  };

  return (
    <>
      <Popover
        open={open}
        onOpenChange={handleOpenChange}
        occludeNativeBrowser={false}
      >
        <PopoverTrigger asChild>{trigger}</PopoverTrigger>
        <PopoverContent
          side="top"
          align={align}
          sideOffset={8}
          data-ello-allow-native-browser="true"
          data-testid="browser-comments-popover"
          className="w-[360px] max-w-[calc(100vw-2rem)] overflow-hidden rounded-xl border border-border bg-popover p-0 text-popover-foreground shadow-xl"
        >
          <div
            aria-label={t('browser.commentsHeader')}
            data-testid="composer-browser-comments-list"
            className="max-h-[420px] divide-y divide-border overflow-y-auto"
          >
            {groups.map((group) => (
              <section
                key={group.groupKey}
                data-testid="browser-comment-site-group"
                data-site-url={group.url}
                className="p-2.5"
              >
                {/* Site group header: clickable Favicon + title on left, circular count badge on right */}
                <div className="mb-2 flex items-center justify-between gap-2 px-1">
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid="browser-comment-site-jump"
                        onClick={() => {
                          handleOpenChange(false);
                          onJumpToSite(group.url);
                        }}
                        className="flex min-w-0 flex-1 items-center gap-2 rounded-md py-0.5 text-left text-sm font-semibold text-foreground transition-colors duration-[120ms] hover:text-primary focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <SiteFavicon src={group.faviconUrl} />
                        <span className="truncate">{group.title}</span>
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="top" align="start">
                      {t('browser.jumpToSite', { site: group.title })}
                    </TooltipContent>
                  </Tooltip>

                  <span
                    data-testid="browser-comment-site-count"
                    className="inline-grid size-5 shrink-0 place-items-center rounded-full bg-muted text-2xs font-medium text-muted-foreground tabular-nums"
                  >
                    {group.items.length}
                  </span>
                </div>

                {/* Comment cards within this site group */}
                <div className="flex flex-col gap-1.5">
                  {group.items.map((item) => {
                    const summary = item.textSnippet.trim() || item.cssSelector;
                    return (
                      <div
                        key={item.id}
                        data-testid="composer-browser-comment-item"
                        className="group/comment rounded-lg p-2.5 transition-colors duration-[120ms] focus-within:bg-accent/65 hover:bg-accent/65"
                      >
                        {/* Top row: vertical bar + italic element summary, hover Edit & Delete */}
                        <div className="mb-2 flex items-start justify-between gap-2">
                          <div className="min-w-0 flex-1 border-l-2 border-muted-foreground/45 pl-2">
                            <p
                              title={summary}
                              className="truncate text-xs text-muted-foreground italic"
                            >
                              {summary}
                            </p>
                          </div>

                          {!readOnly ? (
                            <div className="flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-[120ms] group-focus-within/comment:opacity-100 group-hover/comment:opacity-100 focus-within:opacity-100">
                              {onEdit ? (
                                <Tooltip>
                                  <TooltipTrigger asChild>
                                    <button
                                      type="button"
                                      aria-label={t('browser.commentEdit')}
                                      data-testid="browser-comment-edit-btn"
                                      onClick={() => {
                                        handleOpenChange(false);
                                        onEdit(item);
                                      }}
                                      className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-background/70 hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring"
                                    >
                                      <Pencil
                                        aria-hidden
                                        className="size-3.5"
                                      />
                                    </button>
                                  </TooltipTrigger>
                                  <TooltipContent side="top">
                                    {t('browser.commentEdit')}
                                  </TooltipContent>
                                </Tooltip>
                              ) : null}

                              {onDelete ? (
                                <Tooltip>
                                  <TooltipTrigger asChild>
                                    <button
                                      type="button"
                                      aria-label={t('browser.commentsRemove')}
                                      data-testid="browser-comment-delete-btn"
                                      onClick={() => {
                                        onDelete(item.id);
                                      }}
                                      className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-destructive/15 hover:text-destructive focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring"
                                    >
                                      <Trash2
                                        aria-hidden
                                        className="size-3.5"
                                      />
                                    </button>
                                  </TooltipTrigger>
                                  <TooltipContent side="top">
                                    {t('browser.commentsRemove')}
                                  </TooltipContent>
                                </Tooltip>
                              ) : null}
                            </div>
                          ) : null}
                        </div>

                        {/* Middle: rounded element cropped preview image (click opens Lightbox) */}
                        {renderPreviewImage ? (
                          renderPreviewImage(item, openLightbox)
                        ) : item.screenshotUrl ? (
                          <button
                            type="button"
                            aria-label={t('browser.previewImage')}
                            data-testid="browser-comment-preview-btn"
                            onClick={() => {
                              if (item.screenshotUrl) {
                                openLightbox(item.screenshotUrl, summary);
                              }
                            }}
                            className="mb-2 block max-w-full overflow-hidden rounded-lg border border-border bg-background/60 p-1 text-left transition-opacity duration-[120ms] hover:opacity-95 focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <img
                              src={item.screenshotUrl}
                              alt={summary}
                              className="max-h-28 max-w-full rounded object-contain"
                            />
                          </button>
                        ) : null}

                        {/* Bottom: clear comment body */}
                        <p className="text-xs leading-relaxed break-words whitespace-pre-wrap text-foreground">
                          {item.comment}
                        </p>
                      </div>
                    );
                  })}
                </div>
              </section>
            ))}
          </div>

          {!readOnly && onClearAll ? (
            <div className="flex items-center justify-end border-t border-border bg-muted/40 px-3 py-1.5">
              <button
                type="button"
                data-testid="composer-browser-comments-clear"
                onClick={() => {
                  handleOpenChange(false);
                  onClearAll();
                }}
                className="rounded-sm px-2 py-0.5 text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {t('browser.commentsClearAll')}
              </button>
            </div>
          ) : null}
        </PopoverContent>
      </Popover>

      <ImageLightboxModal
        src={lightbox?.src ?? null}
        fileName={lightbox?.title}
        onClose={() => {
          setLightbox(null);
        }}
      />
    </>
  );
}
