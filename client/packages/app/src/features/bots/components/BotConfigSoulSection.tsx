import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';

import {
  countDocumentLines,
  extractMarkdownToc,
  isImeComposingKeyEvent,
} from './bot-config-helpers';
import type { BotConfigDocMode } from './bot-config-types';
import { BotConfigMarkdownView } from './BotConfigMarkdownView';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

export interface BotConfigSoulSectionProps {
  readonly content: string;
  readonly initialMode?: BotConfigDocMode;
  readonly onSave?: (nextContent: string) => void | Promise<void>;
  readonly onLineCountChange?: (lines: number) => void;
}

/**
 * 5. `SOUL.md` 全幅沉浸式长文档工作区：
 * - 解除 `680px` 表单宽度限制，顶部 `44px` 极简工具栏（文件名 + 行数/保存状态 + `预览 | 源码` + `保存 ⌘S`）；
 * - 预览态采用 `70ch` 舒展排版 + 右侧无框 `本页目录`（宽屏展示、窄屏自动折叠，点击平滑滚动跳转）；
 * - 源码态带同步滚动行号槽，支持未保存脏标记与 `⌘S` / `Ctrl+S` 保存。
 */
export function BotConfigSoulSection({
  content,
  initialMode = 'preview',
  onSave,
  onLineCountChange,
}: BotConfigSoulSectionProps) {
  const { pick } = useRedesignI18n();
  const uid = useId();
  const anchorPrefix = `soul-${uid.replace(/[^a-zA-Z0-9_-]/g, '')}`;

  const [mode, setMode] = useState<BotConfigDocMode>(initialMode);
  const [draft, setDraft] = useState(content);
  const [savedBaseline, setSavedBaseline] = useState(content);
  const [activeTocId, setActiveTocId] = useState<string | null>(null);
  const [isSaving, setIsSaving] = useState(false);
  const [inFlightDraft, setInFlightDraft] = useState<string | null>(null);

  const gutterRef = useRef<HTMLDivElement>(null);
  const prevContentPropRef = useRef(content);
  const mountedRef = useRef(true);
  const savingRef = useRef(false);
  const inFlightDraftRef = useRef<string | null>(null);
  const saveSeqRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // 从草稿与基线精确派生脏标记：改回与基线一致自动归零，异步保存或未传 onSave 时不回卷草稿
  const dirty = draft !== savedBaseline;

  // 仅当外部 content prop 真实变化且当前无未保存改动时同步草稿与基线
  useEffect(() => {
    if (content === prevContentPropRef.current) return;
    prevContentPropRef.current = content;
    if (draft === savedBaseline) {
      setDraft(content);
      setSavedBaseline(content);
    }
  }, [content, draft, savedBaseline]);

  const lineCount = useMemo(() => countDocumentLines(draft), [draft]);
  const toc = useMemo(
    () => extractMarkdownToc(draft, anchorPrefix),
    [draft, anchorPrefix],
  );

  useEffect(() => {
    onLineCountChange?.(lineCount);
  }, [lineCount, onLineCountChange]);

  const effectiveActiveTocId = activeTocId ?? toc[0]?.id ?? null;

  const commitSave = () => {
    const draftToSave = draft;
    // 防连按 ⌘S / 双击保存按钮对同一份草稿并发重入自撞 409
    if (savingRef.current && inFlightDraftRef.current === draftToSave) {
      return;
    }
    if (!onSave) {
      setSavedBaseline(draftToSave);
      return;
    }
    const pending = onSave(draftToSave);
    if (pending && typeof pending.then === 'function') {
      const seq = saveSeqRef.current + 1;
      saveSeqRef.current = seq;
      savingRef.current = true;
      inFlightDraftRef.current = draftToSave;
      setIsSaving(true);
      setInFlightDraft(draftToSave);
      void pending.then(
        () => {
          if (!mountedRef.current) return;
          setSavedBaseline(draftToSave);
          if (saveSeqRef.current === seq) {
            savingRef.current = false;
            inFlightDraftRef.current = null;
            setIsSaving(false);
            setInFlightDraft(null);
          }
        },
        () => {
          if (!mountedRef.current) return;
          if (saveSeqRef.current === seq) {
            savingRef.current = false;
            inFlightDraftRef.current = null;
            setIsSaving(false);
            setInFlightDraft(null);
          }
        },
      );
      return;
    }
    setSavedBaseline(draftToSave);
  };

  const handleRootKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (isImeComposingKeyEvent(event)) return;
    if (
      !event.repeat &&
      !event.altKey &&
      !event.shiftKey &&
      (event.metaKey || event.ctrlKey) &&
      event.key.toLowerCase() === 's'
    ) {
      event.preventDefault();
      commitSave();
    }
  };

  const lineNumbers = useMemo(
    () => Array.from({ length: Math.max(1, lineCount) }, (_, idx) => idx + 1),
    [lineCount],
  );

  return (
    <div
      data-testid="bot-config-section-soul"
      onKeyDown={handleRootKeyDown}
      className="flex min-h-0 flex-1 flex-col overflow-hidden bg-paper"
    >
      {/* 44px 极简工具栏 */}
      <div className="flex min-h-[44px] flex-none flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-paper px-4 py-1.5 @[840px]:px-5">
        <div className="flex min-w-0 items-center gap-2.5">
          <span className="font-mono text-sm font-semibold text-foreground">
            SOUL.md
          </span>
          <span aria-hidden="true" className="text-muted-foreground opacity-50">
            ·
          </span>
          <span
            data-testid="soul-line-status"
            className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"
          >
            {dirty ? (
              <span
                aria-hidden="true"
                data-testid="soul-dirty-dot"
                className="inline-block size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
            ) : null}
            <span>
              {pick({
                zh: `${lineCount} 行 · ${dirty ? '未保存' : '已保存'}`,
                en: `${lineCount} lines · ${dirty ? 'Unsaved' : 'Saved'}`,
              })}
            </span>
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <div
            role="radiogroup"
            aria-label={pick({ zh: '文档模式', en: 'Document mode' })}
            className="inline-flex items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
          >
            <button
              type="button"
              role="radio"
              aria-checked={mode === 'preview'}
              data-testid="soul-mode-preview"
              onClick={() => {
                setMode('preview');
              }}
              className={cn(
                'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                mode === 'preview'
                  ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                  : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
              )}
            >
              {pick({ zh: '预览', en: 'Preview' })}
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={mode === 'source'}
              data-testid="soul-mode-source"
              onClick={() => {
                setMode('source');
              }}
              className={cn(
                'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                mode === 'source'
                  ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                  : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
              )}
            >
              {pick({ zh: '源码', en: 'Source' })}
            </button>
          </div>

          <button
            type="button"
            data-testid="soul-save-btn"
            disabled={isSaving && inFlightDraft === draft}
            aria-busy={isSaving || undefined}
            onClick={commitSave}
            className={cn(
              'ello-press inline-flex h-7 items-center gap-1.5 rounded-[var(--radius-sm)] px-[11px] text-xs font-medium whitespace-nowrap transition-[background-color,color,border-color,opacity] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
              isSaving && inFlightDraft === draft
                ? 'cursor-not-allowed opacity-60'
                : 'cursor-pointer',
              dirty
                ? 'bg-primary text-primary-foreground'
                : 'border border-foreground/[0.07] bg-paper-inset text-muted-foreground pointer-hover:hover:text-foreground',
            )}
          >
            <span>{pick({ zh: '保存', en: 'Save' })}</span>
            <span aria-hidden="true" className="font-mono text-2xs">
              ⌘S
            </span>
          </button>
        </div>
      </div>

      {/* 预览画布 + 右侧本页目录（宽屏展示，窄屏自动折叠） */}
      {mode === 'preview' ? (
        <div className="flex min-h-0 flex-1 overflow-hidden">
          <div
            tabIndex={0}
            aria-label={pick({
              zh: 'SOUL.md 文档内容',
              en: 'SOUL.md document content',
            })}
            className="h-full min-w-0 flex-1 overflow-y-auto px-5 pt-6 pb-14 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset @[840px]:px-11 @[840px]:pt-8 @[840px]:pb-18"
          >
            <BotConfigMarkdownView
              content={draft}
              anchorPrefix={anchorPrefix}
            />
          </div>

          {toc.length > 0 ? (
            <aside
              aria-label={pick({ zh: '本页目录', en: 'On this page' })}
              data-testid="soul-toc"
              className="hidden w-[196px] flex-none overflow-y-auto py-8 pr-[18px] pl-2 select-none @[880px]:block"
            >
              <div className="px-2 pb-2 text-2xs font-medium text-muted-foreground">
                {pick({ zh: '本页目录', en: 'On this page' })}
              </div>
              <nav className="flex flex-col gap-0.5">
                {toc.map((heading) => {
                  const active = heading.id === effectiveActiveTocId;
                  return (
                    <button
                      key={heading.id}
                      type="button"
                      data-testid={`soul-toc-item-${heading.id}`}
                      onClick={() => {
                        setActiveTocId(heading.id);
                        const target = document.getElementById(heading.id);
                        if (
                          target &&
                          typeof target.scrollIntoView === 'function'
                        ) {
                          target.scrollIntoView({
                            behavior: 'smooth',
                            block: 'start',
                          });
                        }
                      }}
                      className={cn(
                        'block w-full cursor-pointer truncate rounded-[var(--radius-sm)] px-2 py-[5px] text-left text-xs transition-[background-color,color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        active
                          ? 'bg-paper-inset font-medium text-foreground'
                          : 'text-muted-foreground pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-foreground',
                      )}
                    >
                      {heading.title}
                    </button>
                  );
                })}
              </nav>
            </aside>
          ) : null}
        </div>
      ) : (
        /* 源码编辑器（带行号槽与滚动同步） */
        <div className="flex min-h-0 flex-1 overflow-hidden bg-paper">
          <div
            ref={gutterRef}
            aria-hidden="true"
            className="w-[54px] flex-none overflow-hidden border-r border-border-subtle bg-[color-mix(in_srgb,var(--floor)_42%,var(--paper))] pt-5 pr-3 pb-12 text-right font-mono text-xs leading-[1.72] text-muted-foreground select-none"
          >
            {lineNumbers.map((num) => (
              <div key={num}>{num}</div>
            ))}
          </div>
          <textarea
            data-testid="soul-source-textarea"
            aria-label={pick({ zh: 'SOUL.md 源码', en: 'SOUL.md source' })}
            value={draft}
            wrap="off"
            spellCheck={false}
            onScroll={(event) => {
              if (gutterRef.current) {
                gutterRef.current.scrollTop = event.currentTarget.scrollTop;
              }
            }}
            onChange={(event) => {
              setDraft(event.target.value);
            }}
            className="h-full min-w-0 flex-1 resize-none overflow-x-auto overflow-y-auto border-0 bg-transparent px-5 pt-5 pb-12 font-mono text-xs leading-[1.72] whitespace-pre text-foreground outline-none @[840px]:px-7"
          />
        </div>
      )}
    </div>
  );
}
