import { ChevronRight } from 'lucide-react';
import {
  Fragment,
  memo,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

import {
  formatTimelineDuration,
  isLongThoughtText,
  parseThoughtParagraphs,
  thoughtPreview,
  type TimelineThoughtNode,
} from '../../model/process-timeline';

import { useI18n } from '@/hooks/use-i18n';
import { useExpanded, useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const CLAMP_MAX_HEIGHT_PX = 220;

/** 轻量渲染行内反引号代码片段（避免在思考微窗中引入重型 Streamdown 布局开销）。 */
function renderInlineCode(text: string) {
  const parts = text.split(/(`[^`\n]+`)/g);
  return parts.map((part, idx) => {
    if (part.length >= 2 && part.startsWith('`') && part.endsWith('`')) {
      return (
        <code key={idx} className="ello-tl-thought-code">
          {part.slice(1, -1)}
        </code>
      );
    }
    return <Fragment key={idx}>{part}</Fragment>;
  });
}

function ThoughtParagraphList({ text }: { text: string }) {
  const paragraphs = useMemo(() => parseThoughtParagraphs(text), [text]);
  if (paragraphs.length === 0) return null;
  return (
    <>
      {paragraphs.map((para, idx) => (
        <p key={idx}>
          {para.heading ? (
            <span className="ello-tl-thought-subhead">{para.heading}</span>
          ) : null}
          {para.body ? renderInlineCode(para.body) : null}
        </p>
      ))}
    </>
  );
}

/**
 * 可限高滚动的思考正文块（Spec §2 状态 C）：
 * - 超出 220px 时自动启用限高内部平滑滚动 + 底部 36px 柔和背景色渐隐遮罩；
 * - 滚动至容器底部时遮罩自动淡出；
 * - `展开全文` / `收起` 按钮独占渐隐区下方独立一行，绝不与文字重叠。
 */
function ClampableThoughtBody({
  text,
  testIdPrefix,
}: {
  text: string;
  testIdPrefix?: string;
}) {
  const { t } = useI18n();
  const scrollRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const [fullExpanded, setFullExpanded] = useState(false);
  const [overflows, setOverflows] = useState(() => isLongThoughtText(text));
  const [atBottom, setAtBottom] = useState(false);

  const measureOverflow = useCallback(() => {
    const scrollEl = scrollRef.current;
    const contentEl = contentRef.current;
    if (!scrollEl) return;

    // 优先测量内部无 padding 包裹元素的真实正文高度，避免限高态 padding-bottom: 18px 导致 207-224px 误判溢出及展开后「收起」按钮消失
    const naturalHeight =
      contentEl && contentEl.scrollHeight > 0
        ? contentEl.scrollHeight
        : scrollEl.scrollHeight > 0
          ? Math.max(
              0,
              scrollEl.scrollHeight -
                (Number.parseFloat(getComputedStyle(scrollEl).paddingBottom) ||
                  0),
            )
          : 0;

    if (naturalHeight > 0) {
      setOverflows(naturalHeight > CLAMP_MAX_HEIGHT_PX);
      setAtBottom(
        scrollEl.scrollTop + scrollEl.clientHeight >= scrollEl.scrollHeight - 4,
      );
    } else {
      // jsdom 等无真实像素高度环境回退到文本行数/长度启发式
      setOverflows(isLongThoughtText(text));
    }
  }, [text]);

  useLayoutEffect(() => {
    measureOverflow();
  }, [measureOverflow, fullExpanded]);

  useEffect(() => {
    const target = contentRef.current ?? scrollRef.current;
    if (!target || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measureOverflow);
    observer.observe(target);
    return () => {
      observer.disconnect();
    };
  }, [measureOverflow]);

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el || el.scrollHeight <= 0) return;
    setAtBottom(el.scrollTop + el.clientHeight >= el.scrollHeight - 4);
  }, []);

  const isClamped = overflows && !fullExpanded;

  return (
    <div>
      <div className="ello-tl-thought-viewport">
        <div
          ref={scrollRef}
          data-testid={testIdPrefix ? `${testIdPrefix}-body` : 'thought-body'}
          data-clamped={isClamped ? 'true' : 'false'}
          tabIndex={isClamped ? 0 : undefined}
          role={isClamped ? 'region' : undefined}
          aria-label={isClamped ? t('timeline.thought') : undefined}
          onScroll={handleScroll}
          className={cn(
            'ello-tl-thought-body',
            isClamped &&
              'ello-tl-thought-body--clamped focus-visible:outline-2 focus-visible:outline-ring',
          )}
        >
          <div
            ref={contentRef}
            data-testid="thought-body-content"
            className="ello-tl-thought-content"
          >
            <ThoughtParagraphList text={text} />
          </div>
        </div>
        {isClamped && (
          <div
            aria-hidden="true"
            data-testid="thought-fade-mask"
            data-at-bottom={atBottom ? 'true' : 'false'}
            className="ello-tl-thought-fade"
          />
        )}
      </div>
      {overflows && (
        <div className="ello-tl-thought-expand-row">
          <button
            type="button"
            data-testid="thought-expand-full-btn"
            aria-expanded={fullExpanded}
            onClick={() => {
              setFullExpanded((prev) => !prev);
            }}
            className="ello-tl-thought-expand-btn ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
          >
            {fullExpanded ? t('timeline.showLess') : t('timeline.showFull')}
          </button>
        </div>
      )}
    </div>
  );
}

/** 状态 C 展开时间线中的单个思考节点（默认单行折叠，点击后限高 220px 展开）。 */
export const TimelineThoughtRow = memo(function TimelineThoughtRow({
  sessionId,
  node,
  defaultOpen = false,
}: {
  sessionId: string;
  node: TimelineThoughtNode;
  defaultOpen?: boolean;
}) {
  const { t } = useI18n();
  const storeKey = `${sessionId}/tl-thought:${node.id}`;
  const stored = useExpanded(storeKey);
  const setExpanded = useWorkbenchActions().setExpanded;
  const open = stored ?? defaultOpen;
  const bodyId = useId();
  const preview = useMemo(() => thoughtPreview(node.text), [node.text]);
  const durationText =
    node.durationMs !== null ? formatTimelineDuration(node.durationMs) : null;

  return (
    <div data-testid="timeline-thought-node">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={bodyId}
        onClick={() => {
          setExpanded(storeKey, !open);
        }}
        className="ello-tl-thought-trigger ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden="true"
          className={cn('ello-tl-chevron size-[11px]', open && 'rotate-90')}
        />
        <span className="shrink-0 font-medium text-muted-foreground">
          {t('timeline.thought')}
        </span>
        {durationText && (
          <>
            <span aria-hidden="true" className="ello-tl-sep">
              ·
            </span>
            <span className="shrink-0 font-mono text-[11.5px] tabular-nums">
              {durationText}
            </span>
          </>
        )}
        {!open && preview && (
          <span className="ello-tl-thought-preview">{preview}</span>
        )}
      </button>

      {open && (
        <div id={bodyId} className="ello-tl-thought-body-wrap">
          <ClampableThoughtBody text={node.text} />
        </div>
      )}
    </div>
  );
});

/** 状态 A 活态聚焦窗中的活跃思考 3–4 行微窗（仅真实溢出且顶部有卷走内容时叠加 16px 顶部渐隐）。 */
export const LiveActiveThoughtWindow = memo(function LiveActiveThoughtWindow({
  node,
  streaming,
}: {
  node: TimelineThoughtNode;
  streaming: boolean;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(true);
  const [showTopFade, setShowTopFade] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const bodyId = useId();
  const durationText =
    node.durationMs !== null ? formatTimelineDuration(node.durationMs) : null;

  const syncTopFade = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const hasOverflow = el.scrollHeight > el.clientHeight + 1;
    setShowTopFade(hasOverflow && el.scrollTop > 1);
  }, []);

  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el || !open) return;
    el.scrollTop = el.scrollHeight;
    syncTopFade();
  }, [node.text, open, syncTopFade]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !open || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(syncTopFade);
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, [open, syncTopFade]);

  return (
    <div data-testid="timeline-live-thought">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={bodyId}
        onClick={() => {
          setOpen((prev) => !prev);
        }}
        className="ello-tl-thought-trigger ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden="true"
          className={cn('ello-tl-chevron size-[11px]', open && 'rotate-90')}
        />
        <span className="shrink-0 font-medium text-muted-foreground">
          {t('timeline.thought')}
        </span>
        {durationText && (
          <>
            <span aria-hidden="true" className="ello-tl-sep">
              ·
            </span>
            <span className="shrink-0 font-mono text-[11.5px] tabular-nums">
              {durationText}
            </span>
          </>
        )}
      </button>

      {open && (
        <div id={bodyId} className="ello-tl-thought-live-window">
          {showTopFade && (
            <div
              aria-hidden="true"
              data-testid="thought-live-fade-top"
              className="ello-tl-thought-live-fade-top"
            />
          )}
          <div
            ref={scrollRef}
            data-testid="thought-live-scroll"
            tabIndex={0}
            role="region"
            aria-label={t('timeline.thought')}
            onScroll={syncTopFade}
            className="ello-tl-thought-live-scroll focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ThoughtParagraphList text={node.text} />
            {streaming && (
              <span
                aria-hidden="true"
                data-testid="thought-streaming-cursor"
                className="ello-tl-streaming-cursor"
              />
            )}
          </div>
        </div>
      )}
    </div>
  );
});

/** 状态 D 轻量任务展开态的扁平思考正文（零二次折叠嵌套，直达内容）。 */
export const LightweightThoughtFlat = memo(function LightweightThoughtFlat({
  node,
}: {
  node: TimelineThoughtNode;
}) {
  return (
    <div data-testid="timeline-lightweight-thought">
      <ClampableThoughtBody text={node.text} />
    </div>
  );
});
