import { Lock, Plus, Search, Trash2, Unlock } from 'lucide-react';
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';

import {
  countDocumentLines,
  filterMemoryFacts,
  filterProjectMemories,
  filterTopicNotes,
  forgetMemoryFactById,
  isImeComposingKeyEvent,
  restoreForgottenMemoryFact,
  type ForgottenFactSnapshot,
} from './bot-config-helpers';
import type {
  BotConfigMemoryFact,
  BotConfigMemoryTab,
  BotConfigProjectMemory,
  BotConfigTopicMode,
  BotConfigTopicNote,
} from './bot-config-types';
import { BotConfigMarkdownView } from './BotConfigMarkdownView';

import { useRedesignI18n } from '@/components/layouts/redesign';
import type { LocalizedText } from '@/lib/i18n';
import { cn } from '@/utils/cn';

const UNDO_BAR_SURFACE_CLASS =
  'bg-popover dark:bg-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))] ring-1 ring-foreground/[0.09] dark:ring-foreground/[0.11] shadow-[var(--shadow-lg)]';

const UNDO_BAR_AUTO_DISMISS_MS = 6000;

function serializeFactIds(facts: readonly BotConfigMemoryFact[]): string {
  return facts.map((item) => item.id).join('\0');
}

export interface BotConfigMemorySectionProps {
  readonly facts: readonly BotConfigMemoryFact[];
  readonly lastTidiedLabel?: string | LocalizedText;
  readonly topicNotes: readonly BotConfigTopicNote[];
  readonly projectMemories: readonly BotConfigProjectMemory[];
  readonly initialTab?: BotConfigMemoryTab;
  readonly onForgetFact?: (factId: string) => void | Promise<void>;
  readonly onRestoreFact?: (
    fact: BotConfigMemoryFact,
    index: number,
  ) => void | Promise<void>;
  readonly onTidyMemory?: () => void | Promise<void>;
  readonly onCreateTopicNote?: () => void;
  readonly onSaveTopicNote?: (
    slug: string,
    nextContent: string,
  ) => void | Promise<void>;
  readonly onDeleteTopicNote?: (slug: string) => void | Promise<void>;
  readonly onToggleTopicLock?: (
    slug: string,
    locked: boolean,
  ) => void | Promise<void>;
}

/**
 * 6. `记忆库`（双层记忆大画布）：
 * - 顶部 `44px` 工具栏切换 `MEMORY.md 索引` | `主题笔记 (memory/*.md)` | `项目记忆` + 实时搜索 + `+ 新建笔记` / `整理索引`；
 * - `MEMORY.md 索引`：清晰只读事实条（日期 + 单行事实 + 来源标 + 遗忘 + 底部撤销条）；
 * - `主题笔记`：左侧 `244px` 文件清单（完整展示长文件名、分类、行数、手动保护锁）+ 右侧全高沉浸式 Markdown 预览/编辑；
 * - `项目记忆`：项目级共享只读记忆浏览。
 */
export function BotConfigMemorySection({
  facts,
  lastTidiedLabel,
  topicNotes,
  projectMemories,
  initialTab = 'topics',
  onForgetFact,
  onRestoreFact,
  onTidyMemory,
  onCreateTopicNote,
  onSaveTopicNote,
  onDeleteTopicNote,
  onToggleTopicLock,
}: BotConfigMemorySectionProps) {
  const { pick } = useRedesignI18n();

  const [activeTab, setActiveTab] = useState<BotConfigMemoryTab>(initialTab);
  const [query, setQuery] = useState('');
  const [localFacts, setLocalFacts] = useState(facts);
  const [undoSnapshot, setUndoSnapshot] =
    useState<ForgottenFactSnapshot | null>(null);

  const [activeTopicSlug, setActiveTopicSlug] = useState(
    topicNotes[0]?.slug ?? '',
  );
  const [topicMode, setTopicMode] = useState<BotConfigTopicMode>('preview');
  const [topicDraft, setTopicDraft] = useState('');
  const [topicBaseline, setTopicBaseline] = useState('');
  const [isSavingTopic, setIsSavingTopic] = useState(false);
  const [inFlightTopicKey, setInFlightTopicKey] = useState<string | null>(null);
  const [isTogglingLock, setIsTogglingLock] = useState(false);

  const [activeProjKey, setActiveProjKey] = useState(
    projectMemories[0]
      ? `${projectMemories[0].project}/${projectMemories[0].slug}`
      : '',
  );

  const mountedRef = useRef(true);
  const topicGutterRef = useRef<HTMLDivElement>(null);
  const latestFactsPropRef = useRef(facts);
  const prevFactsSignatureRef = useRef(serializeFactIds(facts));
  const pendingFactSignaturesRef = useRef<string[]>([]);
  const inFlightFactOpsRef = useRef(0);
  const prevTopicSlugRef = useRef<string | null>(null);
  const prevTopicContentRef = useRef<string>('');
  const topicSavingRef = useRef(false);
  const inFlightTopicKeyRef = useRef<string | null>(null);
  const topicSaveSeqRef = useRef(0);
  const lockTogglingRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // 外部 facts 变更时同步并清理遗忘撤销条；由本组件连删/撤销触发的受控有序回流不打断后续乐观态与撤销条
  useEffect(() => {
    latestFactsPropRef.current = facts;
    const nextSignature = serializeFactIds(facts);
    if (nextSignature === prevFactsSignatureRef.current) {
      if (inFlightFactOpsRef.current === 0) {
        setLocalFacts(facts);
      }
      return;
    }
    prevFactsSignatureRef.current = nextSignature;

    const matchIdx = pendingFactSignaturesRef.current.indexOf(nextSignature);
    if (matchIdx >= 0) {
      pendingFactSignaturesRef.current.splice(0, matchIdx + 1);
      if (pendingFactSignaturesRef.current.length === 0) {
        setLocalFacts(facts);
      }
      return;
    }

    if (inFlightFactOpsRef.current === 0) {
      pendingFactSignaturesRef.current = [];
      setLocalFacts(facts);
      setUndoSnapshot(null);
    }
  }, [facts]);

  // 遗忘撤销条 6s 自动定时消失，卸载或重置时清理定时器
  useEffect(() => {
    if (!undoSnapshot) return;
    const timer = setTimeout(() => {
      setUndoSnapshot(null);
    }, UNDO_BAR_AUTO_DISMISS_MS);
    return () => {
      clearTimeout(timer);
    };
  }, [undoSnapshot]);

  const filteredFacts = useMemo(
    () => filterMemoryFacts(localFacts, query, pick),
    [localFacts, query, pick],
  );
  const filteredTopics = useMemo(
    () => filterTopicNotes(topicNotes, query, pick),
    [topicNotes, query, pick],
  );
  const filteredProjectDocs = useMemo(
    () => filterProjectMemories(projectMemories, query, pick),
    [projectMemories, query, pick],
  );

  const activeTopic =
    filteredTopics.find((n) => n.slug === activeTopicSlug) ??
    filteredTopics[0] ??
    topicNotes[0] ??
    null;

  const activeProjectDoc =
    filteredProjectDocs.find(
      (doc) => `${doc.project}/${doc.slug}` === activeProjKey,
    ) ??
    filteredProjectDocs[0] ??
    projectMemories[0] ??
    null;

  const activeTopicResolvedContent = activeTopic
    ? pick(activeTopic.content)
    : '';
  const activeTopicKey = activeTopic?.slug ?? null;
  const topicDirty = topicDraft !== topicBaseline;

  // 切换主题笔记时立即同步草稿与基线；同一笔记仅当外部内容变化且当前无未保存改动时同步
  useEffect(() => {
    if (activeTopicKey !== prevTopicSlugRef.current) {
      prevTopicSlugRef.current = activeTopicKey;
      prevTopicContentRef.current = activeTopicResolvedContent;
      setTopicDraft(activeTopicResolvedContent);
      setTopicBaseline(activeTopicResolvedContent);
      return;
    }
    if (activeTopicResolvedContent === prevTopicContentRef.current) return;
    prevTopicContentRef.current = activeTopicResolvedContent;
    if (topicDraft === topicBaseline) {
      setTopicDraft(activeTopicResolvedContent);
      setTopicBaseline(activeTopicResolvedContent);
    }
  }, [activeTopicKey, activeTopicResolvedContent, topicDraft, topicBaseline]);

  const handleSelectMemoryTab = (nextTab: BotConfigMemoryTab) => {
    setActiveTab(nextTab);
    if (nextTab !== activeTab) {
      setUndoSnapshot(null);
    }
  };

  const handleForget = (factId: string) => {
    const { nextFacts, snapshot } = forgetMemoryFactById(localFacts, factId);
    if (!snapshot) return;
    const expectedSig = serializeFactIds(nextFacts);
    setLocalFacts(nextFacts);
    setUndoSnapshot(snapshot);

    if (!onForgetFact) return;
    pendingFactSignaturesRef.current.push(expectedSig);
    const pending = onForgetFact(factId);
    if (pending && typeof pending.then === 'function') {
      inFlightFactOpsRef.current += 1;
      void pending.then(
        () => {
          inFlightFactOpsRef.current = Math.max(
            0,
            inFlightFactOpsRef.current - 1,
          );
        },
        () => {
          inFlightFactOpsRef.current = Math.max(
            0,
            inFlightFactOpsRef.current - 1,
          );
          const idx = pendingFactSignaturesRef.current.indexOf(expectedSig);
          if (idx >= 0) {
            pendingFactSignaturesRef.current.splice(idx, 1);
          }
          if (!mountedRef.current) return;
          // 无论后续 refetch 是否成功或签名是否变化，PUT 失败都立即回滚本地列表并清理无效撤销条
          if (inFlightFactOpsRef.current === 0) {
            pendingFactSignaturesRef.current = [];
            setLocalFacts(latestFactsPropRef.current);
          } else {
            setLocalFacts((prev) => restoreForgottenMemoryFact(prev, snapshot));
          }
          setUndoSnapshot((prev) =>
            prev?.fact.id === snapshot.fact.id ? null : prev,
          );
        },
      );
    }
  };

  const handleUndoForget = () => {
    if (!undoSnapshot) return;
    const snapshotToRestore = undoSnapshot;
    const restored = restoreForgottenMemoryFact(localFacts, snapshotToRestore);
    const expectedSig = serializeFactIds(restored);
    setLocalFacts(restored);
    setUndoSnapshot(null);

    if (!onRestoreFact) return;
    pendingFactSignaturesRef.current.push(expectedSig);
    const pending = onRestoreFact(
      snapshotToRestore.fact,
      snapshotToRestore.index,
    );
    if (pending && typeof pending.then === 'function') {
      inFlightFactOpsRef.current += 1;
      void pending.then(
        () => {
          inFlightFactOpsRef.current = Math.max(
            0,
            inFlightFactOpsRef.current - 1,
          );
        },
        () => {
          inFlightFactOpsRef.current = Math.max(
            0,
            inFlightFactOpsRef.current - 1,
          );
          const idx = pendingFactSignaturesRef.current.indexOf(expectedSig);
          if (idx >= 0) {
            pendingFactSignaturesRef.current.splice(idx, 1);
          }
          if (!mountedRef.current) return;
          if (inFlightFactOpsRef.current === 0) {
            pendingFactSignaturesRef.current = [];
            setLocalFacts(latestFactsPropRef.current);
          } else {
            setLocalFacts(
              (prev) =>
                forgetMemoryFactById(prev, snapshotToRestore.fact.id).nextFacts,
            );
          }
        },
      );
    }
  };

  const currentTopicSaveKey = activeTopic
    ? `${activeTopic.slug}\0${topicDraft}`
    : null;

  const commitTopicSave = () => {
    if (!activeTopic) return;
    const draftToSave = topicDraft;
    const saveKey = `${activeTopic.slug}\0${draftToSave}`;
    // 防止连按 ⌘S 或连击保存按钮对同一份主题草稿重入触发自撞 409
    if (topicSavingRef.current && inFlightTopicKeyRef.current === saveKey) {
      return;
    }
    if (!onSaveTopicNote) {
      setTopicBaseline(draftToSave);
      return;
    }
    const pending = onSaveTopicNote(activeTopic.slug, draftToSave);
    if (pending && typeof pending.then === 'function') {
      const seq = topicSaveSeqRef.current + 1;
      topicSaveSeqRef.current = seq;
      topicSavingRef.current = true;
      inFlightTopicKeyRef.current = saveKey;
      setIsSavingTopic(true);
      setInFlightTopicKey(saveKey);
      void pending.then(
        () => {
          if (!mountedRef.current) return;
          setTopicBaseline(draftToSave);
          if (topicSaveSeqRef.current === seq) {
            topicSavingRef.current = false;
            inFlightTopicKeyRef.current = null;
            setIsSavingTopic(false);
            setInFlightTopicKey(null);
          }
        },
        () => {
          if (!mountedRef.current) return;
          if (topicSaveSeqRef.current === seq) {
            topicSavingRef.current = false;
            inFlightTopicKeyRef.current = null;
            setIsSavingTopic(false);
            setInFlightTopicKey(null);
          }
        },
      );
      return;
    }
    setTopicBaseline(draftToSave);
  };

  const handleToggleLock = () => {
    if (!activeTopic || !onToggleTopicLock || lockTogglingRef.current) return;
    const pending = onToggleTopicLock(activeTopic.slug, !activeTopic.locked);
    if (pending && typeof pending.then === 'function') {
      lockTogglingRef.current = true;
      setIsTogglingLock(true);
      void pending
        .catch(() => undefined)
        .finally(() => {
          lockTogglingRef.current = false;
          if (mountedRef.current) {
            setIsTogglingLock(false);
          }
        });
    }
  };

  const handleTopicEditorKeyDown = (
    event: KeyboardEvent<HTMLTextAreaElement>,
  ) => {
    if (isImeComposingKeyEvent(event)) return;
    if (
      !event.repeat &&
      !event.altKey &&
      !event.shiftKey &&
      (event.metaKey || event.ctrlKey) &&
      event.key.toLowerCase() === 's'
    ) {
      event.preventDefault();
      commitTopicSave();
    }
  };

  const topicDraftLineCount = countDocumentLines(topicDraft);
  const topicLineNumbers = useMemo(
    () =>
      Array.from(
        { length: Math.max(1, topicDraftLineCount) },
        (_, idx) => idx + 1,
      ),
    [topicDraftLineCount],
  );

  return (
    <div
      data-testid="bot-config-section-memory"
      className="relative flex min-h-0 flex-1 flex-col overflow-hidden bg-paper"
    >
      {/* 44px 顶部工具栏 */}
      <div className="flex min-h-[44px] flex-none flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-1.5">
        <div
          role="tablist"
          aria-label={pick({ zh: '记忆视图切换', en: 'Memory views' })}
          className="inline-flex max-w-full flex-wrap items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'index'}
            data-testid="memory-tab-index"
            onClick={() => {
              handleSelectMemoryTab('index');
            }}
            className={cn(
              'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
              activeTab === 'index'
                ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
            )}
          >
            {pick({
              zh: `MEMORY.md 索引 (${localFacts.length})`,
              en: `MEMORY.md Index (${localFacts.length})`,
            })}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'topics'}
            data-testid="memory-tab-topics"
            onClick={() => {
              handleSelectMemoryTab('topics');
            }}
            className={cn(
              'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
              activeTab === 'topics'
                ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
            )}
          >
            {pick({
              zh: `主题笔记 (${topicNotes.length})`,
              en: `Topic Notes (${topicNotes.length})`,
            })}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'project'}
            data-testid="memory-tab-project"
            onClick={() => {
              handleSelectMemoryTab('project');
            }}
            className={cn(
              'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
              activeTab === 'project'
                ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
            )}
          >
            {pick({ zh: '项目记忆', en: 'Project Memory' })}
          </button>
        </div>

        <div className="flex max-w-full flex-wrap items-center gap-2">
          <div className="flex h-7 w-[196px] max-w-full items-center gap-1.5 rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset px-2 text-muted-foreground focus-within:border-ring focus-within:bg-paper">
            <Search aria-hidden="true" className="size-3 shrink-0" />
            <input
              type="text"
              data-testid="memory-search-input"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
              }}
              placeholder={pick({
                zh: '搜索记忆与笔记…',
                en: 'Search memory & notes…',
              })}
              aria-label={pick({
                zh: '搜索记忆与笔记',
                en: 'Search memory and notes',
              })}
              className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
            />
          </div>

          {activeTab === 'index' ? (
            <button
              type="button"
              data-testid="memory-tidy-btn"
              onClick={() => {
                void Promise.resolve(onTidyMemory?.()).catch(() => undefined);
              }}
              className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
            >
              {pick({ zh: '整理索引', en: 'Tidy index' })}
            </button>
          ) : null}

          {activeTab === 'topics' ? (
            <button
              type="button"
              data-testid="memory-new-note-btn"
              onClick={onCreateTopicNote}
              className="ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
            >
              <Plus aria-hidden="true" className="size-3" />
              <span>{pick({ zh: '新建笔记', en: 'New note' })}</span>
            </button>
          ) : null}
        </div>
      </div>

      {/* 视图 1：MEMORY.md 只读事实索引 */}
      {activeTab === 'index' ? (
        <div
          data-testid="memory-index-panel"
          className="min-h-0 flex-1 overflow-y-auto px-5 pt-5 pb-14 @[840px]:px-9"
        >
          <div className="mx-auto max-w-[820px]">
            <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3.5 text-xs text-muted-foreground">
              <span>
                {lastTidiedLabel
                  ? pick(lastTidiedLabel)
                  : pick({
                      zh: `只读事实索引 · 共 ${localFacts.length} 条 · 上次整理 2 小时前（扫描 12 次会话）`,
                      en: `Read-only fact index · ${localFacts.length} facts · Last tidied 2h ago (12 sessions)`,
                    })}
              </span>
              <span className="font-mono text-2xs text-muted-foreground">
                MEMORY.md
              </span>
            </div>

            {filteredFacts.length === 0 ? (
              <div className="py-10 text-center text-xs text-muted-foreground">
                {pick({ zh: '未找到匹配的记忆条目', en: 'No matching facts' })}
              </div>
            ) : (
              filteredFacts.map((fact) => (
                <div
                  key={fact.id}
                  data-testid={`memory-fact-${fact.id}`}
                  className="group flex flex-wrap items-baseline gap-x-3.5 gap-y-1 rounded-[var(--radius-sm)] border-b border-border-subtle px-2 py-2.5 transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] pointer-hover:hover:bg-foreground/[0.04]"
                >
                  <span className="w-[82px] flex-none font-mono text-2xs text-muted-foreground">
                    {fact.date}
                  </span>
                  <span className="min-w-0 flex-1 text-sm leading-[1.55] text-foreground">
                    {pick(fact.text)}
                  </span>
                  <span className="shrink-0 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-px text-2xs text-muted-foreground">
                    {pick(fact.source)}
                  </span>
                  <button
                    type="button"
                    data-testid={`memory-forget-${fact.id}`}
                    onClick={() => {
                      handleForget(fact.id);
                    }}
                    className="ello-press shrink-0 cursor-pointer rounded-[var(--radius-xs)] px-[7px] py-0.5 text-2xs text-muted-foreground opacity-100 transition-[opacity,background-color,color] duration-[120ms] ease-[var(--ease-out)] outline-none focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring @[720px]:opacity-0 @[720px]:group-focus-within:opacity-100 @[720px]:group-hover:opacity-100 pointer-hover:hover:bg-destructive/10 pointer-hover:hover:text-destructive"
                  >
                    {pick({ zh: '遗忘', en: 'Forget' })}
                  </button>
                </div>
              ))
            )}
          </div>
        </div>
      ) : null}

      {/* 视图 2：主题笔记（memory/*.md 双栏大画布） */}
      {activeTab === 'topics' ? (
        <div
          data-testid="memory-topics-panel"
          className="flex min-h-0 flex-1 flex-col overflow-hidden @[700px]:flex-row"
        >
          <aside
            aria-label={pick({ zh: '主题笔记列表', en: 'Topic notes' })}
            className="flex max-h-[180px] w-full flex-none flex-col overflow-y-auto border-b border-border-subtle bg-paper px-2.5 pt-3 pb-4 @[700px]:h-full @[700px]:max-h-none @[700px]:w-[228px] @[700px]:border-r @[700px]:border-b-0 @[900px]:w-[244px]"
          >
            <div className="flex items-center justify-between px-2 pt-0.5 pb-2 font-mono text-2xs text-muted-foreground">
              <span>memory/</span>
              <span>{filteredTopics.length}</span>
            </div>
            <div className="flex flex-col gap-0.5">
              {filteredTopics.map((note) => {
                const selected = activeTopic?.slug === note.slug;
                const lines =
                  note.lines ?? countDocumentLines(pick(note.content));
                return (
                  <button
                    key={note.slug}
                    type="button"
                    data-testid={`topic-item-${note.slug}`}
                    aria-current={selected ? 'true' : undefined}
                    onClick={() => {
                      setActiveTopicSlug(note.slug);
                      setTopicMode('preview');
                    }}
                    className={cn(
                      'ello-press flex w-full cursor-pointer flex-col gap-1 rounded-[var(--radius-md)] px-2.5 py-[9px] text-left transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper-inset'
                        : 'pointer-hover:hover:bg-foreground/[0.04]',
                    )}
                  >
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span
                        title={note.slug}
                        className={cn(
                          'min-w-0 flex-1 truncate font-mono text-xs text-foreground',
                          selected ? 'font-semibold' : 'font-medium',
                        )}
                      >
                        {note.slug}
                      </span>
                      {note.locked ? (
                        <Lock
                          aria-hidden="true"
                          className="size-[11px] shrink-0 text-muted-foreground"
                        />
                      ) : null}
                    </div>
                    <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                      <span className="font-medium text-muted-foreground">
                        {pick(note.category)}
                      </span>
                      <span aria-hidden="true">·</span>
                      <span className="font-mono">
                        {pick({ zh: `${lines} 行`, en: `${lines}L` })}
                      </span>
                      <span aria-hidden="true">·</span>
                      <span className="truncate">{pick(note.updatedAt)}</span>
                    </div>
                  </button>
                );
              })}
            </div>
          </aside>

          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
            {activeTopic ? (
              <>
                <div className="flex flex-none flex-wrap items-center justify-between gap-2.5 border-b border-border-subtle px-5 py-3 @[840px]:px-9">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <span className="truncate font-mono text-xs text-muted-foreground">
                      memory /{' '}
                      <strong className="font-semibold text-foreground">
                        {activeTopic.slug}
                      </strong>
                    </span>
                    <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-[7px] text-2xs font-medium text-muted-foreground">
                      {pick(activeTopic.category)}
                    </span>
                    <button
                      type="button"
                      data-testid="topic-lock-toggle-btn"
                      disabled={isTogglingLock}
                      aria-busy={isTogglingLock || undefined}
                      onClick={handleToggleLock}
                      className={cn(
                        'ello-press inline-flex h-5 items-center gap-1 rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-[7px] text-2xs font-medium text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:text-foreground',
                        isTogglingLock
                          ? 'cursor-not-allowed opacity-60'
                          : 'cursor-pointer',
                      )}
                    >
                      {activeTopic.locked ? (
                        <Lock aria-hidden="true" className="size-[11px]" />
                      ) : (
                        <Unlock aria-hidden="true" className="size-[11px]" />
                      )}
                      <span>
                        {activeTopic.locked
                          ? pick({ zh: '手动保护', en: 'Locked' })
                          : pick({ zh: '自动维护', en: 'Auto-managed' })}
                      </span>
                    </button>
                    {onDeleteTopicNote ? (
                      <button
                        type="button"
                        data-testid="topic-delete-btn"
                        aria-label={pick({
                          zh: `删除主题笔记 ${activeTopic.slug}`,
                          en: `Delete topic note ${activeTopic.slug}`,
                        })}
                        onClick={() => {
                          void Promise.resolve(
                            onDeleteTopicNote(activeTopic.slug),
                          ).catch(() => undefined);
                        }}
                        className="ello-press inline-grid size-5 cursor-pointer place-items-center rounded-[var(--radius-xs)] text-muted-foreground transition-[background-color,color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-destructive/10 pointer-hover:hover:text-destructive"
                      >
                        <Trash2 aria-hidden="true" className="size-3" />
                      </button>
                    ) : null}
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    <div
                      role="radiogroup"
                      aria-label={pick({ zh: '笔记模式', en: 'Note mode' })}
                      className="inline-flex items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
                    >
                      <button
                        type="button"
                        role="radio"
                        aria-checked={topicMode === 'preview'}
                        data-testid="topic-mode-preview"
                        onClick={() => {
                          setTopicMode('preview');
                        }}
                        className={cn(
                          'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                          topicMode === 'preview'
                            ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                            : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                        )}
                      >
                        {pick({ zh: '预览', en: 'Preview' })}
                      </button>
                      <button
                        type="button"
                        role="radio"
                        aria-checked={topicMode === 'edit'}
                        data-testid="topic-mode-edit"
                        onClick={() => {
                          setTopicMode('edit');
                        }}
                        className={cn(
                          'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                          topicMode === 'edit'
                            ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                            : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                        )}
                      >
                        {pick({ zh: '编辑', en: 'Edit' })}
                      </button>
                    </div>

                    {topicMode === 'edit' || topicDirty ? (
                      <button
                        type="button"
                        data-testid="topic-save-btn"
                        disabled={
                          isSavingTopic &&
                          inFlightTopicKey === currentTopicSaveKey
                        }
                        aria-busy={isSavingTopic || undefined}
                        onClick={commitTopicSave}
                        className={cn(
                          'ello-press inline-flex h-7 items-center gap-1.5 rounded-[var(--radius-sm)] px-[11px] text-xs font-medium whitespace-nowrap transition-[background-color,color,border-color,opacity] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                          isSavingTopic &&
                            inFlightTopicKey === currentTopicSaveKey
                            ? 'cursor-not-allowed opacity-60'
                            : 'cursor-pointer',
                          topicDirty
                            ? 'bg-primary text-primary-foreground'
                            : 'border border-foreground/[0.07] bg-paper-inset text-muted-foreground pointer-hover:hover:text-foreground',
                        )}
                      >
                        {topicDirty ? (
                          <span
                            aria-hidden="true"
                            data-testid="topic-dirty-dot"
                            className="inline-block size-1.5 shrink-0 rounded-full bg-warning-dot"
                          />
                        ) : null}
                        <span>{pick({ zh: '保存', en: 'Save' })}</span>
                        <span aria-hidden="true" className="font-mono text-2xs">
                          ⌘S
                        </span>
                      </button>
                    ) : null}
                  </div>
                </div>

                {topicMode === 'preview' ? (
                  <div
                    tabIndex={0}
                    aria-label={pick({
                      zh: '主题笔记正文',
                      en: 'Topic note content',
                    })}
                    className="min-h-0 flex-1 overflow-y-auto px-5 pt-6 pb-14 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset @[840px]:px-9 @[840px]:pt-7"
                  >
                    <BotConfigMarkdownView
                      content={topicDraft}
                      anchorPrefix="topic-sec"
                    />
                  </div>
                ) : (
                  <div className="flex min-h-0 flex-1 overflow-hidden bg-paper">
                    <div
                      ref={topicGutterRef}
                      aria-hidden="true"
                      className="w-[54px] flex-none overflow-hidden border-r border-border-subtle bg-[color-mix(in_srgb,var(--floor)_42%,var(--paper))] pt-5 pr-3 pb-12 text-right font-mono text-xs leading-[1.72] text-muted-foreground select-none"
                    >
                      {topicLineNumbers.map((num) => (
                        <div key={num}>{num}</div>
                      ))}
                    </div>
                    <textarea
                      data-testid="topic-editor-textarea"
                      aria-label={pick({
                        zh: '主题笔记编辑器',
                        en: 'Topic note editor',
                      })}
                      value={topicDraft}
                      wrap="off"
                      spellCheck={false}
                      onScroll={(event) => {
                        if (topicGutterRef.current) {
                          topicGutterRef.current.scrollTop =
                            event.currentTarget.scrollTop;
                        }
                      }}
                      onKeyDown={handleTopicEditorKeyDown}
                      onChange={(event) => {
                        setTopicDraft(event.target.value);
                      }}
                      className="h-full min-w-0 flex-1 resize-none overflow-x-auto overflow-y-auto border-0 bg-transparent px-5 pt-5 pb-12 font-mono text-xs leading-[1.72] whitespace-pre text-foreground outline-none @[840px]:px-7"
                    />
                  </div>
                )}
              </>
            ) : (
              <div className="flex flex-1 items-center justify-center p-8 text-xs text-muted-foreground">
                {pick({
                  zh: '暂无匹配的主题笔记',
                  en: 'No matching topic notes',
                })}
              </div>
            )}
          </div>
        </div>
      ) : null}

      {/* 视图 3：项目记忆（共享只读文档） */}
      {activeTab === 'project' ? (
        <div
          data-testid="memory-project-panel"
          className="flex min-h-0 flex-1 flex-col overflow-hidden @[700px]:flex-row"
        >
          <aside
            aria-label={pick({ zh: '项目共享记忆', en: 'Project memory' })}
            className="flex max-h-[180px] w-full flex-none flex-col overflow-y-auto border-b border-border-subtle bg-paper px-2.5 pt-3 pb-4 @[700px]:h-full @[700px]:max-h-none @[700px]:w-[228px] @[700px]:border-r @[700px]:border-b-0 @[900px]:w-[244px]"
          >
            <div className="flex items-center justify-between px-2 pt-0.5 pb-2 font-mono text-2xs text-muted-foreground">
              <span>{pick({ zh: '项目共享', en: 'Shared' })}</span>
              <span>{filteredProjectDocs.length}</span>
            </div>
            <div className="flex flex-col gap-0.5">
              {filteredProjectDocs.map((doc) => {
                const docKey = `${doc.project}/${doc.slug}`;
                const selected =
                  activeProjectDoc !== null &&
                  `${activeProjectDoc.project}/${activeProjectDoc.slug}` ===
                    docKey;
                return (
                  <button
                    key={docKey}
                    type="button"
                    data-testid={`project-memory-item-${doc.slug}`}
                    aria-current={selected ? 'true' : undefined}
                    onClick={() => {
                      setActiveProjKey(docKey);
                    }}
                    className={cn(
                      'ello-press flex w-full cursor-pointer flex-col gap-1 rounded-[var(--radius-md)] px-2.5 py-[9px] text-left transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper-inset'
                        : 'pointer-hover:hover:bg-foreground/[0.04]',
                    )}
                  >
                    <span
                      title={doc.slug}
                      className={cn(
                        'truncate font-mono text-xs text-foreground',
                        selected ? 'font-semibold' : 'font-medium',
                      )}
                    >
                      {doc.slug}
                    </span>
                    <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                      <span className="font-mono font-medium">
                        {doc.project}
                      </span>
                      <span aria-hidden="true">·</span>
                      <span className="truncate">{pick(doc.updatedAt)}</span>
                    </div>
                  </button>
                );
              })}
            </div>
          </aside>

          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
            {activeProjectDoc ? (
              <>
                <div className="flex flex-none flex-wrap items-center justify-between gap-2.5 border-b border-border-subtle px-5 py-3 @[840px]:px-9">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <span className="truncate font-mono text-xs text-muted-foreground">
                      {activeProjectDoc.project} /{' '}
                      <strong className="font-semibold text-foreground">
                        {activeProjectDoc.slug}
                      </strong>
                    </span>
                    <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-[7px] text-2xs font-medium text-muted-foreground">
                      {pick({ zh: '只读共享', en: 'Read-only shared' })}
                    </span>
                  </div>
                </div>
                <div
                  tabIndex={0}
                  aria-label={pick({
                    zh: '项目共享记忆正文',
                    en: 'Project memory content',
                  })}
                  className="min-h-0 flex-1 overflow-y-auto px-5 pt-6 pb-14 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset @[840px]:px-9 @[840px]:pt-7"
                >
                  <BotConfigMarkdownView
                    content={pick(activeProjectDoc.content)}
                    anchorPrefix="proj-sec"
                  />
                </div>
              </>
            ) : (
              <div className="flex flex-1 items-center justify-center p-8 text-xs text-muted-foreground">
                {pick({
                  zh: '暂无匹配的项目共享记忆',
                  en: 'No matching project memories',
                })}
              </div>
            )}
          </div>
        </div>
      ) : null}

      {/* 遗忘撤销浮动条 */}
      {undoSnapshot ? (
        <div
          role="status"
          data-testid="memory-undo-bar"
          className={cn(
            'ello-enter-chip absolute bottom-[18px] left-1/2 z-40 flex h-9 -translate-x-1/2 items-center gap-3 rounded-[var(--radius-md)] px-3 text-xs whitespace-nowrap text-foreground',
            UNDO_BAR_SURFACE_CLASS,
          )}
        >
          <span>
            {pick({
              zh: '已遗忘 1 条索引记忆',
              en: 'Forgot 1 index fact',
            })}
          </span>
          <button
            type="button"
            data-testid="memory-undo-btn"
            onClick={handleUndoForget}
            className="ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
          >
            {pick({ zh: '撤销', en: 'Undo' })}
          </button>
        </div>
      ) : null}
    </div>
  );
}
