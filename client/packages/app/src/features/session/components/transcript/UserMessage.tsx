import {
  ChevronLeft,
  ChevronRight,
  FileText,
  GitBranchPlus,
  MessageSquareText,
  Reply,
  Undo2,
} from 'lucide-react';
import {
  Fragment,
  memo,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';

import { channelLabel, type EventInput } from '../../model/event-input';
import type { InputImage } from '../../model/steps';

import { CopyActionButton } from './CopyActionButton';
import type { ReplyQuote } from './transcript-state';
import {
  parseUserMessageTokens,
  type UserMessageSegment,
} from './user-message-tokens';
import {
  renderCompactUserMarkdown,
  splitLeadingUserQuote,
} from './UserMessageMarkdown';
import { UserMessageTokenChip } from './UserMessageTokenChip';

import {
  BrowserCommentsPopover,
  type BrowserCommentCardItem,
} from '@/components/browser-comments/BrowserCommentsPopover';
import { ImageLightboxModal } from '@/components/image-lightbox/ImageLightboxModal';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useBots, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { SessionBranchGroup } from '@/lib/api';
import { parseAntigravityBrowserComments } from '@/lib/desktop';
import { formatMessageTime } from '@/lib/i18n';
import { getOverlaysActions } from '@/store/overlays';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const COLLAPSE_LINES = 12;

/** 气泡里的一张图：记录里的图片按 ref 从服务取，待发消息里的图片直接用 data URL。 */
export type BubbleImage =
  | { kind: 'record'; sessionId: string; image: InputImage }
  | { kind: 'local'; url: string };

interface Props {
  text: string;
  /** 可选：外层已解析好的结构化片段（优先直接渲染，未传时自动从 `text` 解析行内芯片）。 */
  segments?: readonly UserMessageSegment[];
  images?: readonly BubbleImage[];
  /** 已存进收件目录的文件，或待发消息里的文件名。 */
  files?: readonly string[];
  /** 来自哪个渠道；App 发的不标。 */
  channel?: string;
  /** 你回复时带进来的、Ello 之前发的消息。 */
  carried?: EventInput['carried'];
  /** 通过 Reply 引用条发送时关联的被引用回复锚点（可点击回跳）。 */
  replyQuote?: ReplyQuote;
  /** 点击引用锚点回跳到原回复。 */
  onJumpToQuote?: (stepKey: string) => void;
  /** 发送时间（ISO 或 HH:MM）。 */
  at?: string;
  /** 点击回退到此处（打开双模式安全 Rewind 弹窗）。 */
  onRewind?: () => void;
  /** 当前引擎是否原生支持任意节点回退（false 时隐藏 Rewind，由 Edit & Fork 承接）。 */
  nativeRewindSupported?: boolean;
  /** 当前会话是否正在运行（运行中禁用 Rewind 并附 Tooltip）。 */
  running?: boolean;
  /** 点击 Edit & Fork（始终可用；非原生回退引擎下为唯一回溯编辑入口）。 */
  onEditAndFork?: () => void;
  /** 同源分叉分支组（仅 `branches.length > 1` 时在气泡左下角渲染 `< 1 / 2 >` 胶囊）。 */
  branchGroup?: SessionBranchGroup;
  /** 切换到同源兄弟分支的回调。 */
  onSelectBranch?: (sessionId: string) => void;
  /** 气泡下方的一行状态（待发、失败）。 */
  footer?: ReactNode;
  pending?: boolean;
  /** 可选受控网页批注 Popover 开关态（用于跨乐观发送与持久化交接保持展开）。 */
  browserCommentsOpen?: boolean;
  onBrowserCommentsOpenChange?: (open: boolean) => void;
}

/** 你的话：右对齐浅底气泡、保留换行、行内渲染 @bot/@file//cmd/$skill/#chat 原子芯片、无损还原 Antigravity 网页批注只读分组详情与全窗 Lightbox。 */
export const UserMessage = memo(function UserMessage({
  text,
  segments,
  images = [],
  files = [],
  channel,
  carried = [],
  replyQuote,
  onJumpToQuote,
  at,
  onRewind,
  nativeRewindSupported = true,
  running = false,
  onEditAndFork,
  branchGroup,
  onSelectBranch,
  footer,
  pending,
  browserCommentsOpen,
  onBrowserCommentsOpenChange,
}: Props) {
  const { locale, pick, t } = useI18n();
  const { bots } = useBots();
  const [expanded, setExpanded] = useState(false);
  const [quoteExpanded, setQuoteExpanded] = useState(false);
  const [quoteOverflows, setQuoteOverflows] = useState(false);
  const quoteBoxRef = useRef<HTMLDivElement>(null);
  const [preview, setPreview] = useState<{
    src: string;
    title?: string;
  } | null>(null);

  // 确定性无损剥离 Antigravity 网页批注协议块，气泡内绝不裸露原始协议文本
  const parsedBrowser = useMemo(
    () => parseAntigravityBrowserComments(text),
    [text],
  );
  const hasBrowserComments = parsedBrowser.comments.length > 0;
  const rawDisplayText = hasBrowserComments
    ? parsedBrowser.cleanUserText
    : text;
  const splitQuote = useMemo(
    () => splitLeadingUserQuote(rawDisplayText),
    [rawDisplayText],
  );
  const displayText = splitQuote.bodyText;
  const inlineQuoteMarkdown =
    splitQuote.quotedMarkdown ?? replyQuote?.excerpt ?? null;

  useLayoutEffect(() => {
    const el = quoteBoxRef.current;
    if (!el || !inlineQuoteMarkdown) {
      setQuoteOverflows(false);
      return;
    }
    const textLong =
      inlineQuoteMarkdown.length > 200 ||
      inlineQuoteMarkdown.split('\n').length > 4;
    setQuoteOverflows(el.scrollHeight > 78 || textLong);
  }, [inlineQuoteMarkdown]);

  const consumedImageSet = useMemo(
    () => new Set(parsedBrowser.consumedImageIndices),
    [parsedBrowser.consumedImageIndices],
  );
  const visibleImages = useMemo(
    () =>
      hasBrowserComments
        ? images.filter((_, idx) => !consumedImageSet.has(idx))
        : images,
    [consumedImageSet, hasBrowserComments, images],
  );

  const commentImageById = useMemo(() => {
    const map = new Map<string, BubbleImage>();
    for (const item of parsedBrowser.comments) {
      if (item.imageIndex !== undefined) {
        const img = images[item.imageIndex];
        if (img) map.set(item.id, img);
      }
    }
    return map;
  }, [images, parsedBrowser.comments]);

  const commentCardItems = useMemo<readonly BrowserCommentCardItem[]>(
    () =>
      parsedBrowser.comments.map((item) => ({
        id: item.id,
        url: item.url,
        pageTitle: item.pageTitle,
        faviconUrl: item.faviconUrl,
        cssSelector: item.cssSelector,
        textSnippet: item.textSnippet,
        comment: item.comment,
        screenshotUrl: null,
      })),
    [parsedBrowser.comments],
  );

  const long = displayText.split('\n').length > COLLAPSE_LINES;
  const source =
    channel && channel !== 'app' ? channelLabel(channel, locale) : null;
  const showRewindAction = Boolean(onRewind) && nativeRewindSupported;
  const showBranchCapsule = Boolean(
    branchGroup && branchGroup.branches.length > 1,
  );
  const showActions =
    !pending &&
    (Boolean(displayText || text) ||
      Boolean(at) ||
      showRewindAction ||
      Boolean(onEditAndFork));

  const renderedSegments = useMemo<readonly UserMessageSegment[]>(() => {
    if (segments && segments.length > 0 && !splitQuote.quotedMarkdown) {
      // 若乐观消息的 segments 不含原始协议块，直接沿用（保留 @bot/@file/$skill 芯片）
      const hasRawProtocol = segments.some(
        (seg) =>
          seg.type === 'text' && seg.text.includes('Comments on artifact URI:'),
      );
      if (!hasRawProtocol) {
        return segments;
      }
    }
    return displayText
      ? parseUserMessageTokens(displayText, { knownBots: bots })
      : [];
  }, [bots, displayText, segments, splitQuote.quotedMarkdown]);

  const commentCountLabel =
    parsedBrowser.comments.length === 1
      ? t('browser.commentsSingle')
      : t('browser.commentsPlural', { count: parsedBrowser.comments.length });

  const handleJumpToSite = (url: string) => {
    const wb = getWorkbenchState();
    const activeSpace = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
    const activeBotId =
      activeSpace && activeSpace.startsWith('bot:')
        ? activeSpace.slice(4)
        : null;
    if (activeBotId) {
      const layout = wb.spacesByKey[botSpaceKey(activeBotId)];
      const existingBrowser = [
        ...(layout?.secondary?.tabs ?? []),
        ...(layout?.primary.tabs ?? []),
      ].find((item) => item.kind === 'browser');
      getWorkbenchActions().openToolTab(
        activeBotId,
        {
          kind: 'browser',
          id: existingBrowser?.id,
          browserTabId: existingBrowser?.browserTabId,
          title: existingBrowser?.title ?? url,
          url,
          focus: true,
        },
        'secondary',
      );
    } else {
      getWorkbenchActions().openPanelTab({ id: 'browser', kind: 'browser' });
    }
    getOverlaysActions().requestBrowserNavigate(url);
  };

  return (
    <div
      data-testid="user-message"
      data-pending={pending ? 'true' : 'false'}
      className="group/msg group/user group/turn flex w-full flex-col items-end gap-1"
      tabIndex={-1}
    >
      {replyQuote && (
        <button
          type="button"
          onClick={() => {
            onJumpToQuote?.(replyQuote.stepKey);
          }}
          className="flex max-w-[min(78%,42rem)] items-center gap-1.5 rounded-md px-1.5 py-0.5 text-left text-2xs text-muted-foreground transition-colors duration-[150ms] focus-visible:outline-2 focus-visible:outline-ring pointer-hover:hover:bg-accent/60 pointer-hover:hover:text-foreground"
        >
          <Reply aria-hidden className="size-3 shrink-0" />
          <span className="shrink-0 font-medium">
            {t('reply.quotedLabel')}
            {replyQuote.authorLabel ? ` ${replyQuote.authorLabel}` : ''}
          </span>
          <span className="min-w-0 truncate">{replyQuote.excerpt}</span>
        </button>
      )}
      {carried.map((item, index) => (
        <div
          key={index}
          className="flex max-w-[min(78%,42rem)] items-start gap-1.5 text-2xs text-muted-foreground"
        >
          <Reply aria-hidden className="mt-0.5 size-3 shrink-0" />
          <span className="line-clamp-2">
            {pick({
              zh: `回复 Ello ${item.sentAt} 的消息：${item.text}`,
              en: `Replying to Ello (${item.sentAt}): ${item.text}`,
            })}
          </span>
        </div>
      ))}

      {/* 手动附带的图片排在气泡上方右对齐（已剔除归属网页批注的局部裁剪图） */}
      {visibleImages.length > 0 && (
        <div
          data-testid="user-message-images"
          className="flex max-w-[min(78%,42rem)] flex-wrap justify-end gap-1.5"
        >
          {stableImageEntries(visibleImages).map(({ key, image }, index) => (
            <Thumb
              key={key}
              index={index}
              image={image}
              onOpen={(src) => {
                setPreview({ src });
              }}
            />
          ))}
        </div>
      )}

      {/* 冻结规范 §5.1：气泡严格 w-fit 自适应收缩，与底部操作栏解耦，发送 hi 绝不被操作栏撑宽 */}
      {(hasBrowserComments ||
        files.length > 0 ||
        Boolean(inlineQuoteMarkdown) ||
        renderedSegments.length > 0) && (
        <div
          data-slot="user-message-bubble"
          className={cn(
            'w-fit max-w-[min(78%,42rem)] min-w-0 rounded-[12px] border border-border/70 bg-muted px-3.5 py-2 text-base leading-[22px] text-foreground shadow-none',
            pending && 'opacity-70',
          )}
        >
          {hasBrowserComments && (
            <div
              className={cn(
                (renderedSegments.length > 0 ||
                  files.length > 0 ||
                  Boolean(inlineQuoteMarkdown)) &&
                  'mb-2 border-b border-border pb-2',
              )}
            >
              <BrowserCommentsPopover
                items={commentCardItems}
                readOnly
                open={browserCommentsOpen}
                onOpenChange={onBrowserCommentsOpenChange}
                align="end"
                onJumpToSite={handleJumpToSite}
                renderPreviewImage={(cardItem, openLightbox) => {
                  const img = commentImageById.get(cardItem.id);
                  if (!img) return null;
                  const summary =
                    cardItem.textSnippet.trim() || cardItem.cssSelector;
                  return (
                    <BubbleCommentImage
                      image={img}
                      summary={summary}
                      onOpen={(src) => {
                        openLightbox(src, summary);
                      }}
                    />
                  );
                }}
                trigger={
                  <button
                    type="button"
                    data-testid="user-message-browser-comments-trigger"
                    className="inline-flex items-center gap-1.5 rounded-sm text-xs font-medium text-link transition-opacity duration-[120ms] hover:opacity-85 focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <MessageSquareText
                      aria-hidden
                      className="size-3.5 shrink-0"
                    />
                    <span className="tabular-nums">{commentCountLabel}</span>
                  </button>
                }
              />
            </div>
          )}

          {/* 冻结规范 §5.2：气泡顶部引用预览块（紧凑 Markdown 渲染 + 76px 默认折叠与展开全部/收起） */}
          {inlineQuoteMarkdown && (
            <div
              data-testid="user-message-quote-block"
              className="mb-2 rounded-[8px] border border-l-2 border-border/60 border-l-muted-foreground/50 bg-background/60 px-2.5 py-2"
            >
              <div
                ref={quoteBoxRef}
                className={cn(
                  'overflow-hidden text-xs leading-[18px] break-words text-muted-foreground',
                  !quoteExpanded && 'max-h-[76px]',
                )}
              >
                {renderCompactUserMarkdown(inlineQuoteMarkdown, 'quote')}
              </div>
              {quoteOverflows && (
                <button
                  type="button"
                  data-testid="user-message-quote-toggle"
                  onClick={() => {
                    setQuoteExpanded((prev) => !prev);
                  }}
                  className="mt-1 cursor-pointer text-2xs font-medium text-link hover:underline focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {quoteExpanded
                    ? pick({ zh: '收起', en: 'Show less' })
                    : pick({ zh: '展开全部', en: 'Show more' })}
                </button>
              )}
            </div>
          )}

          {files.length > 0 && (
            <div className="mb-1.5 flex flex-col gap-1">
              {files.map((name, index) => (
                <div
                  key={index}
                  className="flex items-center gap-1.5 text-xs text-muted-foreground"
                >
                  <FileText aria-hidden className="size-3.5 shrink-0" />
                  <span className="truncate">{name}</span>
                </div>
              ))}
            </div>
          )}

          {renderedSegments.length > 0 && (
            <div
              data-testid="user-message-body"
              className={cn(
                'min-w-0 break-words',
                long && !expanded && 'line-clamp-[12]',
              )}
            >
              {renderedSegments.map((segment, index) =>
                segment.type === 'text' ? (
                  <Fragment key={index}>
                    {renderCompactUserMarkdown(segment.text, `seg-${index}`)}
                  </Fragment>
                ) : (
                  <UserMessageTokenChip key={index} segment={segment} />
                ),
              )}
            </div>
          )}

          {long && (
            <button
              type="button"
              onClick={() => {
                setExpanded(!expanded);
              }}
              className="mt-1 text-2xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
            >
              {expanded
                ? pick({ zh: '收起', en: 'Show less' })
                : pick({ zh: '展开全部', en: 'Show more' })}
            </button>
          )}
        </div>
      )}

      {/* 独立兄弟行：操作栏与分支胶囊绝不反向撑宽极短用户气泡 */}
      {(showActions || showBranchCapsule) && (
        <div
          data-testid="user-message-footer-row"
          className={cn(
            'flex items-center gap-2 self-end',
            showBranchCapsule ? 'w-full justify-between' : 'justify-end',
          )}
        >
          {showBranchCapsule && branchGroup && (
            <BranchSwitcherCapsule
              group={branchGroup}
              onSelectBranch={onSelectBranch}
            />
          )}
          {showActions && (
            <div
              data-testid="user-message-actions"
              className="flex h-6 items-center justify-end gap-1 text-muted-foreground opacity-0 transition-opacity duration-[120ms] ease-[var(--ease-out)] group-focus-within/msg:opacity-100 group-hover/msg:opacity-100 [@media(pointer:coarse)]:opacity-100"
            >
              {(displayText || text) && (
                <CopyActionButton
                  text={rawDisplayText || text}
                  label={t('msg.copy')}
                />
              )}
              {at && (
                <span className="px-1 font-mono text-2xs text-muted-foreground/80 tabular-nums">
                  {formatMessageTime(locale, at)}
                </span>
              )}
              {showRewindAction && onRewind && (
                <IconAction
                  label={t('msg.rewind')}
                  tooltip={running ? t('msg.rewindRunning') : t('msg.rewind')}
                  disabled={running}
                  onClick={onRewind}
                  testId="user-message-rewind-btn"
                >
                  <Undo2 aria-hidden className="size-3.5" />
                </IconAction>
              )}
              {onEditAndFork && (
                <IconAction
                  label={t('msg.editAndFork')}
                  tooltip={
                    nativeRewindSupported
                      ? t('msg.editAndForkTooltip')
                      : t('msg.editAndForkFallbackTooltip')
                  }
                  onClick={onEditAndFork}
                  testId="user-message-edit-fork-btn"
                >
                  <GitBranchPlus aria-hidden className="size-3.5" />
                </IconAction>
              )}
            </div>
          )}
        </div>
      )}
      {(source || footer) && (
        <div className="flex items-center gap-2 text-2xs text-muted-foreground">
          {source && (
            <span>{pick({ zh: `来自${source}`, en: `From ${source}` })}</span>
          )}
          {footer}
        </div>
      )}

      <ImageLightboxModal
        src={preview?.src ?? null}
        fileName={preview?.title}
        onClose={() => {
          setPreview(null);
        }}
      />
    </div>
  );
});

function BubbleCommentImage({
  image,
  summary,
  onOpen,
}: {
  image: BubbleImage;
  summary: string;
  onOpen: (src: string) => void;
}) {
  const { t } = useI18n();
  const url = useImageUrl(image);
  if (!url) return null;
  return (
    <button
      type="button"
      aria-label={t('browser.previewImage')}
      data-testid="browser-comment-preview-btn"
      onClick={() => {
        onOpen(url);
      }}
      className="mb-2 block max-w-full overflow-hidden rounded-lg border border-border bg-background/60 p-1 text-left transition-opacity duration-[120ms] hover:opacity-95 focus-visible:outline-2 focus-visible:outline-ring"
    >
      <img
        src={url}
        alt={summary}
        className="max-h-28 max-w-full rounded object-contain"
      />
    </button>
  );
}

function Thumb({
  image,
  index,
  onOpen,
}: {
  image: BubbleImage;
  index: number;
  onOpen: (url: string) => void;
}) {
  const { pick } = useI18n();
  const url = useImageUrl(image);
  return (
    <button
      type="button"
      aria-label={pick({
        zh: `查看图片 ${index + 1}`,
        en: `View image ${index + 1}`,
      })}
      disabled={!url}
      onClick={() => {
        if (url) onOpen(url);
      }}
      className="size-16 overflow-hidden rounded-lg border border-border/60 bg-background transition-opacity duration-[120ms] hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
    >
      {url && <img src={url} alt="" className="size-16 object-cover" />}
    </button>
  );
}

function stableImageEntries(
  images: readonly BubbleImage[],
): { key: string; image: BubbleImage }[] {
  const counts = new Map<string, number>();
  return images.map((image, index) => {
    const base =
      image.kind === 'local'
        ? `local:${image.url}`
        : `record:${image.image.ref ?? image.image.url ?? index}`;
    const seen = counts.get(base) ?? 0;
    counts.set(base, seen + 1);
    return { key: seen === 0 ? base : `${base}#${seen}`, image };
  });
}

/** 记录里的图片按 ref 取一次（服务缓存 object URL）；用 `{ key, url }` 防切换竞态。 */
function useImageUrl(image: BubbleImage): string | null {
  const shell = useShell();
  const direct = image.kind === 'local' ? image.url : (image.image.url ?? null);
  const ref = image.kind === 'record' ? image.image.ref : null;
  const sessionId = image.kind === 'record' ? image.sessionId : null;
  const refKey = !direct && ref && sessionId ? `${sessionId}:${ref}` : null;
  const [loaded, setLoaded] = useState<{ key: string; url: string } | null>(
    null,
  );
  useEffect(() => {
    if (!refKey || !ref || !sessionId || !shell) return;
    let alive = true;
    shell.imageUrl(sessionId, ref).then(
      (url) => {
        if (alive) setLoaded({ key: refKey, url });
      },
      () => undefined,
    );
    return () => {
      alive = false;
    };
  }, [refKey, ref, sessionId, shell]);
  if (direct) return direct;
  return loaded && loaded.key === refKey ? loaded.url : null;
}

function BranchSwitcherCapsule({
  group,
  onSelectBranch,
}: {
  group: SessionBranchGroup;
  onSelectBranch?: (sessionId: string) => void;
}) {
  const { t } = useI18n();
  const total = group.branches.length;
  const currentIndex = Math.max(0, Math.min(group.current_index, total - 1));
  const prevBranch = currentIndex > 0 ? group.branches[currentIndex - 1] : null;
  const nextBranch =
    currentIndex < total - 1 ? group.branches[currentIndex + 1] : null;

  return (
    <div
      data-testid="branch-switcher-capsule"
      aria-label={t('msg.branchCount', {
        current: currentIndex + 1,
        total,
      })}
      className="inline-flex h-5 items-center gap-0.5 rounded-[5px] border border-border/70 bg-background px-1 font-mono text-[11px] text-muted-foreground tabular-nums"
    >
      <button
        type="button"
        aria-label={t('msg.branchPrev')}
        data-testid="branch-switcher-prev"
        disabled={!prevBranch || !onSelectBranch}
        onClick={() => {
          if (prevBranch && onSelectBranch) {
            onSelectBranch(prevBranch.session_id);
          }
        }}
        className="inline-flex size-4 items-center justify-center rounded-[3px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-35"
      >
        <ChevronLeft aria-hidden className="size-3" />
      </button>
      <span className="px-0.5 select-none">
        {currentIndex + 1} / {total}
      </span>
      <button
        type="button"
        aria-label={t('msg.branchNext')}
        data-testid="branch-switcher-next"
        disabled={!nextBranch || !onSelectBranch}
        onClick={() => {
          if (nextBranch && onSelectBranch) {
            onSelectBranch(nextBranch.session_id);
          }
        }}
        className="inline-flex size-4 items-center justify-center rounded-[3px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-35"
      >
        <ChevronRight aria-hidden className="size-3" />
      </button>
    </div>
  );
}

function IconAction({
  label,
  tooltip,
  disabled = false,
  testId,
  onClick,
  children,
}: {
  label: string;
  tooltip?: string;
  disabled?: boolean;
  testId?: string;
  onClick: () => void;
  children: ReactNode;
}) {
  const button = (
    <button
      type="button"
      aria-label={label}
      data-testid={testId}
      disabled={disabled}
      onClick={onClick}
      className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40"
    >
      {children}
    </button>
  );

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        {disabled ? (
          <span tabIndex={0} className="inline-flex">
            {button}
          </span>
        ) : (
          button
        )}
      </TooltipTrigger>
      <TooltipContent>{tooltip ?? label}</TooltipContent>
    </Tooltip>
  );
}
