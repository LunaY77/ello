import { useCallback, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

import {
  computeSelectionToolbarPosition,
  DEFAULT_TOOLBAR_WIDTH,
  type SelectionToolbarPosition,
  type TranscriptSelectionPayload,
} from './selection-toolbar-position';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const EXCLUDED_SELECTOR =
  'input, textarea, [contenteditable="true"], button, [data-testid="composer-editor"], [data-testid="selection-action-toolbar"]';

interface ActiveSelectionState {
  payload: TranscriptSelectionPayload;
  position: SelectionToolbarPosition;
}

function isMacPlatform(): boolean {
  if (typeof navigator === 'undefined') return true;
  const uaDataPlatform = (
    navigator as Navigator & { userAgentData?: { platform?: string } }
  ).userAgentData?.platform;
  const source = uaDataPlatform ?? navigator.userAgent;
  return /mac|iphone|ipad|ipod/i.test(source);
}

function elementOfNode(node: Node | null): Element | null {
  if (!node) return null;
  if (node instanceof Element) return node;
  return node.parentElement;
}

function isInsideExcludedControl(node: Node | null): boolean {
  const el = elementOfNode(node);
  return Boolean(el?.closest(EXCLUDED_SELECTOR));
}

function resolveSelectionStepKey(node: Node | null): string | undefined {
  const el = elementOfNode(node);
  const host = el?.closest<HTMLElement>('[data-step-key]');
  return host?.dataset.stepKey || undefined;
}

function readSelectionRect(range: Range): DOMRect | null {
  const clientRects = range.getClientRects();
  if (clientRects.length > 0) {
    const last = clientRects[clientRects.length - 1];
    const first = clientRects[0];
    if (last && first && (last.width > 0 || last.height > 0)) {
      return new DOMRect(
        last.left,
        first.top,
        Math.max(last.width, 1),
        Math.max(last.bottom - first.top, last.height, 1),
      );
    }
  }
  const bounding = range.getBoundingClientRect();
  if (bounding.width === 0 && bounding.height === 0) return null;
  return bounding;
}

export interface SelectionActionToolbarPillProps {
  onQuote: () => void;
  onSideQuestion: () => void;
  placement?: 'bottom' | 'top';
  className?: string;
}

/**
 * 纯展示态全圆角划词浮动双项胶囊（对标 Antigravity `uploaded_media_18`）：
 * `引用 ⌘L | 顺便追问 ⌘E` / `Quote ⌘L | Side Question ⌘E`
 */
export function SelectionActionToolbarPill({
  onQuote,
  onSideQuestion,
  placement = 'bottom',
  className,
}: SelectionActionToolbarPillProps) {
  const { pick } = useI18n();
  const isMac = isMacPlatform();
  const quoteShortcut = isMac ? '⌘L' : 'Ctrl+L';
  const sideShortcut = isMac ? '⌘E' : 'Ctrl+E';

  return (
    <div
      role="toolbar"
      aria-label={pick({ zh: '划词操作', en: 'Selection actions' })}
      data-testid="selection-action-toolbar"
      data-placement={placement}
      data-reduced-motion="fade"
      className={cn(
        'inline-flex h-8 items-center overflow-hidden rounded-full border border-border bg-popover text-popover-foreground shadow-md dark:shadow-lg',
        'animate-in duration-[140ms] ease-[var(--ease-out)] fade-in-0 zoom-in-[0.96]',
        placement === 'bottom'
          ? 'origin-top slide-in-from-top-1'
          : 'origin-bottom slide-in-from-bottom-1',
        className,
      )}
    >
      <button
        type="button"
        data-testid="selection-action-quote"
        onMouseDown={(event) => {
          event.preventDefault();
        }}
        onClick={onQuote}
        className="inline-flex h-full cursor-pointer items-center gap-1.5 pr-3 pl-3.5 transition-colors duration-[100ms] focus-visible:outline-2 focus-visible:outline-ring active:bg-accent/80 pointer-hover:hover:bg-accent"
      >
        <span className="text-xs font-medium whitespace-nowrap text-foreground">
          {pick({ zh: '引用', en: 'Quote' })}
        </span>
        <span className="text-xs font-normal whitespace-nowrap text-muted-foreground tabular-nums">
          {quoteShortcut}
        </span>
      </button>
      <span aria-hidden="true" className="w-px self-stretch bg-border" />
      <button
        type="button"
        data-testid="selection-action-side-question"
        onMouseDown={(event) => {
          event.preventDefault();
        }}
        onClick={onSideQuestion}
        className="inline-flex h-full cursor-pointer items-center gap-1.5 pr-3.5 pl-3 transition-colors duration-[100ms] focus-visible:outline-2 focus-visible:outline-ring active:bg-accent/80 pointer-hover:hover:bg-accent"
      >
        <span className="text-xs font-medium whitespace-nowrap text-foreground">
          {pick({ zh: '顺便追问', en: 'Side Question' })}
        </span>
        <span className="text-xs font-normal whitespace-nowrap text-muted-foreground tabular-nums">
          {sideShortcut}
        </span>
      </button>
    </div>
  );
}

export interface SelectionActionToolbarProps {
  /** 仅在该容器内的消息正文选区生效（忽略输入框、按钮与工具栏自身）。 */
  containerRef: React.RefObject<HTMLElement | null>;
  onQuote: (payload: TranscriptSelectionPayload) => void;
  onSideQuestion: (payload: TranscriptSelectionPayload) => void;
}

/** 对话流划词浮动菜单控制器：监听容器内非空选区，提供防视口裁切浮窗与 `⌘L` / `⌘E` 快捷键。 */
export function SelectionActionToolbar({
  containerRef,
  onQuote,
  onSideQuestion,
}: SelectionActionToolbarProps) {
  const [active, setActive] = useState<ActiveSelectionState | null>(null);
  const toolbarWrapRef = useRef<HTMLDivElement>(null);
  const activeRef = useRef<ActiveSelectionState | null>(null);
  useEffect(() => {
    activeRef.current = active;
  }, [active]);

  const clearSelectionAndClose = useCallback(() => {
    setActive(null);
    const sel = window.getSelection();
    if (sel && !sel.isCollapsed) {
      sel.removeAllRanges();
    }
  }, []);

  const readActiveSelection = useCallback((): ActiveSelectionState | null => {
    const container = containerRef.current;
    if (!container) return null;
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0) return null;

    const text = sel.toString().trim();
    if (!text) return null;

    const range = sel.getRangeAt(0);
    const ancestor = range.commonAncestorContainer;
    if (!container.contains(ancestor)) return null;
    if (
      isInsideExcludedControl(ancestor) ||
      isInsideExcludedControl(sel.anchorNode) ||
      isInsideExcludedControl(sel.focusNode)
    ) {
      return null;
    }

    const rect = readSelectionRect(range);
    if (!rect) return null;

    const containerRect = container.getBoundingClientRect();
    if (
      containerRect.height > 0 &&
      (rect.bottom < containerRect.top || rect.top > containerRect.bottom)
    ) {
      return null;
    }

    const measuredWidth =
      toolbarWrapRef.current?.getBoundingClientRect().width ||
      DEFAULT_TOOLBAR_WIDTH;
    const position = computeSelectionToolbarPosition(
      rect,
      window.innerWidth,
      window.innerHeight,
      measuredWidth,
    );

    const stepKey =
      resolveSelectionStepKey(ancestor) ??
      resolveSelectionStepKey(sel.anchorNode) ??
      resolveSelectionStepKey(sel.focusNode);

    return {
      payload: { text, stepKey },
      position,
    };
  }, [containerRef]);

  const syncSelection = useCallback(() => {
    setActive(readActiveSelection());
  }, [readActiveSelection]);

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;

    const handleMouseUp = () => {
      requestAnimationFrame(() => {
        syncSelection();
      });
    };

    const handleSelectionChange = () => {
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed || !sel.toString().trim()) {
        if (activeRef.current !== null) setActive(null);
        return;
      }
      if (activeRef.current !== null) {
        syncSelection();
      }
    };

    const handleDocumentMouseDown = (event: MouseEvent) => {
      const target = event.target;
      if (target instanceof Node && toolbarWrapRef.current?.contains(target)) {
        return;
      }
      if (activeRef.current !== null) {
        setActive(null);
      }
    };

    const handleScroll = () => {
      if (activeRef.current !== null) {
        syncSelection();
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && activeRef.current !== null) {
        setActive(null);
        return;
      }
      const mod = event.metaKey || event.ctrlKey;
      if (!mod || event.shiftKey || event.altKey) return;
      const lower = event.key.toLowerCase();
      if (lower !== 'l' && lower !== 'e') return;

      const current = activeRef.current ?? readActiveSelection();
      if (!current) return;

      event.preventDefault();
      event.stopPropagation();
      if (lower === 'l') {
        onQuote(current.payload);
      } else {
        onSideQuestion(current.payload);
      }
      clearSelectionAndClose();
    };

    container.addEventListener('mouseup', handleMouseUp);
    container.addEventListener('scroll', handleScroll, { passive: true });
    document.addEventListener('selectionchange', handleSelectionChange);
    document.addEventListener('mousedown', handleDocumentMouseDown);
    window.addEventListener('keydown', handleKeyDown, true);
    window.addEventListener('resize', handleScroll);

    return () => {
      container.removeEventListener('mouseup', handleMouseUp);
      container.removeEventListener('scroll', handleScroll);
      document.removeEventListener('selectionchange', handleSelectionChange);
      document.removeEventListener('mousedown', handleDocumentMouseDown);
      window.removeEventListener('keydown', handleKeyDown, true);
      window.removeEventListener('resize', handleScroll);
    };
  }, [
    clearSelectionAndClose,
    containerRef,
    onQuote,
    onSideQuestion,
    readActiveSelection,
    syncSelection,
  ]);

  if (!active || typeof document === 'undefined') return null;

  return createPortal(
    <div
      ref={toolbarWrapRef}
      style={{
        position: 'fixed',
        left: `${active.position.left}px`,
        top: `${active.position.top}px`,
        zIndex: 60,
      }}
    >
      <SelectionActionToolbarPill
        placement={active.position.placement}
        onQuote={() => {
          const payload = active.payload;
          onQuote(payload);
          clearSelectionAndClose();
        }}
        onSideQuestion={() => {
          const payload = active.payload;
          onSideQuestion(payload);
          clearSelectionAndClose();
        }}
      />
    </div>,
    document.body,
  );
}
