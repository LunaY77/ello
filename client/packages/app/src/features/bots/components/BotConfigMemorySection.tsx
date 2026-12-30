import {
  Archive,
  BookOpen,
  FileText,
  Lock,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldAlert,
  Sparkles,
  Trash2,
  Unlock,
} from 'lucide-react';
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
  hasMeaningfulFactDate,
  isImeComposingKeyEvent,
  restoreForgottenMemoryFact,
  type ForgottenFactSnapshot,
} from './bot-config-helpers';
import type {
  BotConfigDocMode,
  BotConfigMemoryFact,
  BotConfigMemoryItemKey,
  BotConfigMemoryTab,
  BotConfigProjectMemory,
  BotConfigTidyReceipt,
  BotConfigTopicMode,
  BotConfigTopicNote,
} from './bot-config-types';
import { BotConfigMarkdownView } from './BotConfigMarkdownView';
import { BotConfigSoulSection } from './BotConfigSoulSection';

import { useChromeI18n } from '@/components/layouts/chrome';
import {
  MemoryCandidateCard,
  formatMemorySourceTrustLabel,
  type MemoryCandidateData,
} from '@/features/approvals';
import type { LocalizedText } from '@/lib/i18n';
import { cn } from '@/utils/cn';

const UNDO_BAR_SURFACE_CLASS =
  'bg-popover dark:bg-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))] ring-1 ring-foreground/[0.09] dark:ring-foreground/[0.11] shadow-[var(--shadow-lg)]';

const UNDO_BAR_AUTO_DISMISS_MS = 6000;

function serializeFactIds(facts: readonly BotConfigMemoryFact[]): string {
  return facts.map((item) => item.id).join('\0');
}

function resolveInitialItemKey(params: {
  readonly initialSelectedItem?: BotConfigMemoryItemKey;
  readonly initialTab?: BotConfigMemoryTab;
  readonly hasSoul: boolean;
  readonly topicNotes: readonly BotConfigTopicNote[];
  readonly projectMemories: readonly BotConfigProjectMemory[];
}): BotConfigMemoryItemKey {
  const {
    initialSelectedItem,
    initialTab,
    hasSoul,
    topicNotes,
    projectMemories,
  } = params;
  if (initialSelectedItem) {
    if (initialSelectedItem === 'soul' && !hasSoul) {
      return 'index';
    }
    return initialSelectedItem;
  }
  if (initialTab === 'index') return 'index';
  if (initialTab === 'project' && projectMemories[0]) {
    return `project:${projectMemories[0].project}/${projectMemories[0].slug}`;
  }
  if (initialTab === 'topics' && topicNotes[0]) {
    return `topic:${topicNotes[0].slug}`;
  }
  if (hasSoul) return 'soul';
  return 'index';
}

export interface BotConfigMemorySectionProps {
  /** 可选 `SOUL.md` 正文；传入后纳入左侧统一文件清单首位并在右侧全宽预览/编辑。 */
  readonly soulContent?: string;
  readonly initialSoulMode?: BotConfigDocMode;
  readonly onSaveSoul?: (nextContent: string) => void | Promise<void>;
  readonly onSoulLineCountChange?: (lines: number) => void;
  readonly facts: readonly BotConfigMemoryFact[];
  readonly lastTidiedLabel?: string | LocalizedText;
  readonly tidyReceipt?: BotConfigTidyReceipt | null;
  readonly memoryCandidates?: readonly MemoryCandidateData[];
  readonly topicNotes: readonly BotConfigTopicNote[];
  readonly projectMemories: readonly BotConfigProjectMemory[];
  /** 可选初始选中文件键（优先级高于 `initialTab`）。 */
  readonly initialSelectedItem?: BotConfigMemoryItemKey;
  /** 可选初始视图提示（用于深链直达 `MEMORY.md` / 主题笔记 / 项目记忆）。 */
  readonly initialTab?: BotConfigMemoryTab;
  readonly onForgetFact?: (factId: string) => void | Promise<void>;
  readonly onRestoreFact?: (
    fact: BotConfigMemoryFact,
    index: number,
  ) => void | Promise<void>;
  readonly onTidyMemory?: () => void | Promise<void>;
  readonly onUndoTidyMemory?: (runId: string) => void | Promise<void>;
  readonly onRebuildMemory?: () => void | Promise<void>;
  readonly onCreateTopicNote?: () => void;
  readonly onSaveTopicNote?: (
    slug: string,
    nextContent: string,
  ) => void | Promise<void>;
  readonly onArchiveTopicNote?: (slug: string) => void | Promise<void>;
  readonly onRestoreTopicNote?: (slug: string) => void | Promise<void>;
  readonly onDeleteTopicNote?: (slug: string) => void | Promise<void>;
  readonly onToggleTopicLock?: (
    slug: string,
    locked: boolean,
  ) => void | Promise<void>;
  readonly onSaveProjectMemory?: (
    projectId: string,
    slug: string,
    nextContent: string,
  ) => void | Promise<void>;
  readonly onArchiveProjectMemory?: (
    projectId: string,
    slug: string,
  ) => void | Promise<void>;
}

/**
 * 扁平 2 栏「人设与记忆」工作区：
 * - 左侧单条分组文件清单集中列出 `SOUL.md`、`MEMORY.md`、`memory/*.md` 主题笔记与项目共享记忆，
 *   顶部集成统一搜索框与 `+` 新建笔记按钮，零多级嵌套子标签；
 * - 右侧全宽专注 Markdown 阅读、编辑、`MEMORY.md` 事实管理（遗忘/撤销/整理）与 `SOUL.md` 源码编辑。
 */
export function BotConfigMemorySection({
  soulContent,
  initialSoulMode = 'preview',
  onSaveSoul,
  onSoulLineCountChange,
  facts,
  lastTidiedLabel,
  tidyReceipt = null,
  memoryCandidates = [],
  topicNotes,
  projectMemories,
  initialSelectedItem,
  initialTab,
  onForgetFact,
  onRestoreFact,
  onTidyMemory,
  onUndoTidyMemory,
  onRebuildMemory,
  onCreateTopicNote,
  onSaveTopicNote,
  onArchiveTopicNote,
  onRestoreTopicNote,
  onDeleteTopicNote,
  onToggleTopicLock,
  onSaveProjectMemory,
  onArchiveProjectMemory,
}: BotConfigMemorySectionProps) {
  const { pick } = useChromeI18n();
  const hasSoul = soulContent !== undefined;

  const [selectedItem, setSelectedItem] = useState<BotConfigMemoryItemKey>(() =>
    resolveInitialItemKey({
      initialSelectedItem,
      initialTab,
      hasSoul,
      topicNotes,
      projectMemories,
    }),
  );
  const [query, setQuery] = useState('');
  const [localFacts, setLocalFacts] = useState(facts);
  const [undoSnapshot, setUndoSnapshot] =
    useState<ForgottenFactSnapshot | null>(null);
  const [soulLineCount, setSoulLineCount] = useState(() =>
    soulContent !== undefined ? countDocumentLines(soulContent) : 0,
  );

  const [topicMode, setTopicMode] = useState<BotConfigTopicMode>('preview');
  const [topicDraft, setTopicDraft] = useState('');
  const [topicBaseline, setTopicBaseline] = useState('');
  const [isSavingTopic, setIsSavingTopic] = useState(false);
  const [inFlightTopicKey, setInFlightTopicKey] = useState<string | null>(null);
  const [isTogglingLock, setIsTogglingLock] = useState(false);
  const [projectMode, setProjectMode] = useState<BotConfigTopicMode>('preview');
  const [projectDraft, setProjectDraft] = useState('');
  const [projectBaseline, setProjectBaseline] = useState('');
  const [isSavingProject, setIsSavingProject] = useState(false);
  const [isUndoingTidy, setIsUndoingTidy] = useState(false);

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

  useEffect(() => {
    if (soulContent !== undefined) {
      setSoulLineCount(countDocumentLines(soulContent));
    }
  }, [soulContent]);

  // 外部传入显式初始定位变化时同步切换选中文档（如深链切换）
  useEffect(() => {
    if (!initialSelectedItem) return;
    if (initialSelectedItem === 'soul' && !hasSoul) return;
    setSelectedItem(initialSelectedItem);
  }, [hasSoul, initialSelectedItem]);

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

  const normalizedQuery = query.trim().toLowerCase();

  const filteredFacts = useMemo(
    () => filterMemoryFacts(localFacts, query, pick),
    [localFacts, query, pick],
  );
  const filteredTopics = useMemo(
    () => filterTopicNotes(topicNotes, query, pick),
    [topicNotes, query, pick],
  );
  const activeFilteredTopics = useMemo(
    () =>
      filteredTopics.filter(
        (n) => n.status !== 'archived' && n.status !== 'superseded',
      ),
    [filteredTopics],
  );
  const archivedFilteredTopics = useMemo(
    () =>
      filteredTopics.filter(
        (n) => n.status === 'archived' || n.status === 'superseded',
      ),
    [filteredTopics],
  );
  const filteredProjectDocs = useMemo(
    () => filterProjectMemories(projectMemories, query, pick),
    [projectMemories, query, pick],
  );

  const showSoulInList = useMemo(() => {
    if (!hasSoul) return false;
    if (!normalizedQuery) return true;
    return (
      'soul.md'.includes(normalizedQuery) ||
      soulContent.toLowerCase().includes(normalizedQuery)
    );
  }, [hasSoul, normalizedQuery, soulContent]);

  const showIndexInList = useMemo(() => {
    if (!normalizedQuery) return true;
    return 'memory.md'.includes(normalizedQuery) || filteredFacts.length > 0;
  }, [filteredFacts.length, normalizedQuery]);

  // 解析当前有效选中条目：若所选主题或项目笔记被删除，平稳回退到首个可用文件
  const resolvedSelection = useMemo<BotConfigMemoryItemKey>(() => {
    if (selectedItem === 'soul' && hasSoul) {
      return 'soul';
    }
    if (selectedItem === 'index') {
      return 'index';
    }
    if (selectedItem.startsWith('topic:')) {
      const slug = selectedItem.slice('topic:'.length);
      if (topicNotes.some((n) => n.slug === slug)) {
        return selectedItem;
      }
      if (topicNotes[0]) return `topic:${topicNotes[0].slug}`;
      return hasSoul ? 'soul' : 'index';
    }
    if (selectedItem.startsWith('project:')) {
      const key = selectedItem.slice('project:'.length);
      if (projectMemories.some((d) => `${d.project}/${d.slug}` === key)) {
        return selectedItem;
      }
      if (projectMemories[0]) {
        return `project:${projectMemories[0].project}/${projectMemories[0].slug}`;
      }
      return hasSoul ? 'soul' : 'index';
    }
    return hasSoul ? 'soul' : 'index';
  }, [hasSoul, projectMemories, selectedItem, topicNotes]);

  const activeTopic = useMemo(() => {
    if (!resolvedSelection.startsWith('topic:')) return null;
    const slug = resolvedSelection.slice('topic:'.length);
    return topicNotes.find((n) => n.slug === slug) ?? null;
  }, [resolvedSelection, topicNotes]);

  const activeProjectDoc = useMemo(() => {
    if (!resolvedSelection.startsWith('project:')) return null;
    const key = resolvedSelection.slice('project:'.length);
    return (
      projectMemories.find((doc) => `${doc.project}/${doc.slug}` === key) ??
      null
    );
  }, [projectMemories, resolvedSelection]);

  const activeTopicResolvedContent = activeTopic
    ? pick(activeTopic.content)
    : '';
  const activeTopicKey = activeTopic?.slug ?? null;
  const isArchivedTopic =
    activeTopic?.status === 'archived' || activeTopic?.status === 'superseded';
  const topicDirty = !isArchivedTopic && topicDraft !== topicBaseline;

  useEffect(() => {
    if (isArchivedTopic && topicMode !== 'preview') {
      setTopicMode('preview');
    }
  }, [isArchivedTopic, topicMode]);

  const activeProjectResolvedContent = activeProjectDoc
    ? pick(activeProjectDoc.content)
    : '';
  const activeProjectKey = activeProjectDoc
    ? `${activeProjectDoc.project}/${activeProjectDoc.slug}`
    : null;
  const projectDirty = projectDraft !== projectBaseline;

  useEffect(() => {
    setProjectDraft(activeProjectResolvedContent);
    setProjectBaseline(activeProjectResolvedContent);
    setProjectMode('preview');
  }, [activeProjectKey, activeProjectResolvedContent]);

  const commitProjectSave = () => {
    if (
      !activeProjectDoc ||
      !activeProjectDoc.projectId ||
      !activeProjectDoc.writable ||
      !onSaveProjectMemory ||
      isSavingProject
    ) {
      return;
    }
    const draftToSave = projectDraft;
    setIsSavingProject(true);
    void Promise.resolve(
      onSaveProjectMemory(
        activeProjectDoc.projectId,
        activeProjectDoc.slug,
        draftToSave,
      ),
    )
      .then(() => {
        if (mountedRef.current) {
          setProjectBaseline(draftToSave);
        }
      })
      .catch(() => undefined)
      .finally(() => {
        if (mountedRef.current) {
          setIsSavingProject(false);
        }
      });
  };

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

  const selectFile = (next: BotConfigMemoryItemKey) => {
    setSelectedItem(next);
    if (next !== 'index') {
      setUndoSnapshot(null);
    }
    if (next.startsWith('topic:')) {
      setTopicMode('preview');
    }
  };

  const handleSoulLineCountChange = (lines: number) => {
    setSoulLineCount(lines);
    onSoulLineCountChange?.(lines);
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
    if (!activeTopic || isArchivedTopic) return;
    const draftToSave = topicDraft;
    const saveKey = `${activeTopic.slug}\0${draftToSave}`;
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
    if (
      !activeTopic ||
      isArchivedTopic ||
      !onToggleTopicLock ||
      lockTogglingRef.current
    ) {
      return;
    }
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

  const handleProjectEditorKeyDown = (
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
      commitProjectSave();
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

  const hasAnyListMatches =
    showSoulInList ||
    showIndexInList ||
    filteredTopics.length > 0 ||
    filteredProjectDocs.length > 0;

  return (
    <div
      data-testid="bot-config-section-memory"
      className="relative flex min-h-0 flex-1 flex-col overflow-hidden bg-paper @[700px]:flex-row"
    >
      {/* 左侧统一分组文件清单（SOUL.md + MEMORY.md + memory/*.md + 项目共享记忆） */}
      <aside
        aria-label={pick({
          zh: '人设与记忆文件清单',
          en: 'Persona and memory files',
        })}
        data-testid="memory-file-list"
        className="flex max-h-[220px] w-full flex-none flex-col overflow-hidden border-b border-border-subtle bg-[color-mix(in_srgb,var(--floor)_34%,var(--paper))] @[700px]:h-full @[700px]:max-h-none @[700px]:w-[236px] @[700px]:border-r @[700px]:border-b-0 @[920px]:w-[252px]"
      >
        {/* 顶部轻量搜索 + 新建笔记按钮 */}
        <div className="flex flex-none items-center gap-1.5 border-b border-border-subtle px-2.5 py-2">
          <div className="flex h-7 min-w-0 flex-1 items-center gap-1.5 rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper px-2 text-muted-foreground focus-within:border-ring">
            <Search aria-hidden="true" className="size-3 shrink-0" />
            <input
              type="text"
              data-testid="memory-search-input"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
              }}
              placeholder={pick({
                zh: '搜索人设与记忆…',
                en: 'Search files & notes…',
              })}
              aria-label={pick({
                zh: '搜索人设与记忆',
                en: 'Search persona and memory',
              })}
              className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
            />
          </div>

          {onCreateTopicNote ? (
            <button
              type="button"
              data-testid="memory-new-note-btn"
              aria-label={pick({ zh: '新建主题笔记', en: 'New topic note' })}
              onClick={onCreateTopicNote}
              className="ello-press inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] border border-border bg-paper text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
            >
              <Plus aria-hidden="true" className="size-3.5" />
            </button>
          ) : null}
        </div>

        {/* 单条分组文件树 */}
        <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-2 py-2.5">
          {!hasAnyListMatches ? (
            <div className="px-2 py-6 text-center text-xs text-muted-foreground">
              {pick({ zh: '未找到匹配文件', en: 'No matching files' })}
            </div>
          ) : null}

          {/* 分组 1：核心文件（SOUL.md / MEMORY.md） */}
          {showSoulInList || showIndexInList ? (
            <div className="flex flex-col gap-0.5">
              <div className="px-2 pb-1 text-2xs font-medium text-muted-foreground">
                {pick({ zh: '核心文档', en: 'Core' })}
              </div>

              {showSoulInList ? (
                <button
                  type="button"
                  data-testid="memory-file-soul"
                  aria-current={
                    resolvedSelection === 'soul' ? 'true' : undefined
                  }
                  onClick={() => {
                    selectFile('soul');
                  }}
                  className={cn(
                    'ello-press flex h-8 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] px-2 text-left transition-[background-color,color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                    resolvedSelection === 'soul'
                      ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                      : 'font-medium text-muted-foreground pointer-hover:hover:bg-foreground/[0.045] pointer-hover:hover:text-foreground',
                  )}
                >
                  <FileText aria-hidden="true" className="size-3.5 shrink-0" />
                  <span className="min-w-0 flex-1 truncate font-mono text-xs">
                    SOUL.md
                  </span>
                  <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                    {pick({
                      zh: `${soulLineCount} 行`,
                      en: `${soulLineCount}L`,
                    })}
                  </span>
                </button>
              ) : null}

              {showIndexInList ? (
                <button
                  type="button"
                  data-testid="memory-file-index"
                  aria-current={
                    resolvedSelection === 'index' ? 'true' : undefined
                  }
                  onClick={() => {
                    selectFile('index');
                  }}
                  className={cn(
                    'ello-press flex h-8 w-full cursor-pointer items-center gap-2 rounded-[var(--radius-md)] px-2 text-left transition-[background-color,color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                    resolvedSelection === 'index'
                      ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                      : 'font-medium text-muted-foreground pointer-hover:hover:bg-foreground/[0.045] pointer-hover:hover:text-foreground',
                  )}
                >
                  <BookOpen aria-hidden="true" className="size-3.5 shrink-0" />
                  <span className="min-w-0 flex-1 truncate font-mono text-xs">
                    MEMORY.md
                  </span>
                  <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                    {pick({
                      zh: `${localFacts.length} 条`,
                      en: `${localFacts.length}`,
                    })}
                  </span>
                </button>
              ) : null}
            </div>
          ) : null}

          {/* 分组 2：活跃主题笔记（memory/*.md） */}
          {activeFilteredTopics.length > 0 ||
          (!normalizedQuery && topicNotes.length === 0) ? (
            <div className="flex flex-col gap-0.5">
              <div className="flex items-center justify-between px-2 pb-1 text-2xs font-medium text-muted-foreground">
                <span className="font-mono">memory/</span>
                <span className="font-mono tabular-nums">
                  {activeFilteredTopics.length}
                </span>
              </div>

              {activeFilteredTopics.length === 0 ? (
                <div className="px-2 py-2 text-2xs text-muted-foreground">
                  {pick({ zh: '暂无主题笔记', en: 'No topic notes' })}
                </div>
              ) : (
                activeFilteredTopics.map((note) => {
                  const itemKey: BotConfigMemoryItemKey = `topic:${note.slug}`;
                  const selected = resolvedSelection === itemKey;
                  const lines =
                    note.lines ?? countDocumentLines(pick(note.content));
                  const trust = formatMemorySourceTrustLabel(note.source);
                  return (
                    <button
                      key={note.slug}
                      type="button"
                      data-testid={`topic-item-${note.slug}`}
                      aria-current={selected ? 'true' : undefined}
                      onClick={() => {
                        selectFile(itemKey);
                      }}
                      className={cn(
                        'ello-press flex w-full cursor-pointer flex-col gap-0.5 rounded-[var(--radius-md)] px-2 py-2 text-left transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        selected
                          ? 'bg-paper shadow-[var(--shadow-sm)]'
                          : 'pointer-hover:hover:bg-foreground/[0.045]',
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
                        {trust.untrusted ? (
                          <ShieldAlert
                            aria-hidden="true"
                            className="size-3 shrink-0 text-destructive"
                          />
                        ) : null}
                        {note.locked ? (
                          <Lock
                            aria-hidden="true"
                            className="size-[11px] shrink-0 text-muted-foreground"
                          />
                        ) : null}
                      </div>
                      <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                        <span>{pick(note.category)}</span>
                        <span aria-hidden="true">·</span>
                        <span className="font-mono tabular-nums">
                          {pick({ zh: `${lines} 行`, en: `${lines}L` })}
                        </span>
                        <span aria-hidden="true">·</span>
                        <span className="truncate">{pick(note.updatedAt)}</span>
                      </div>
                    </button>
                  );
                })
              )}
            </div>
          ) : null}

          {/* 分组 2b：归档区（memory/archive/*.md） */}
          {archivedFilteredTopics.length > 0 ? (
            <div
              data-testid="memory-archived-group"
              className="flex flex-col gap-0.5"
            >
              <div className="flex items-center justify-between px-2 pb-1 text-2xs font-medium text-muted-foreground">
                <span className="inline-flex items-center gap-1">
                  <Archive aria-hidden="true" className="size-3" />
                  <span>{pick({ zh: '已归档', en: 'Archived' })}</span>
                </span>
                <span className="font-mono tabular-nums">
                  {archivedFilteredTopics.length}
                </span>
              </div>
              {archivedFilteredTopics.map((note) => {
                const itemKey: BotConfigMemoryItemKey = `topic:${note.slug}`;
                const selected = resolvedSelection === itemKey;
                return (
                  <button
                    key={note.slug}
                    type="button"
                    data-testid={`archived-topic-item-${note.slug}`}
                    aria-current={selected ? 'true' : undefined}
                    onClick={() => {
                      selectFile(itemKey);
                    }}
                    className={cn(
                      'ello-press flex w-full cursor-pointer flex-col gap-0.5 rounded-[var(--radius-md)] px-2 py-2 text-left opacity-80 transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper opacity-100 shadow-[var(--shadow-sm)]'
                        : 'pointer-hover:hover:bg-foreground/[0.045]',
                    )}
                  >
                    <span
                      title={note.slug}
                      className="truncate font-mono text-xs text-muted-foreground"
                    >
                      {note.slug}
                    </span>
                    <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                      <span>
                        {note.status === 'superseded'
                          ? pick({ zh: '已替代', en: 'Superseded' })
                          : pick({ zh: '已归档', en: 'Archived' })}
                      </span>
                      <span aria-hidden="true">·</span>
                      <span className="truncate">{pick(note.updatedAt)}</span>
                    </div>
                  </button>
                );
              })}
            </div>
          ) : null}

          {/* 分组 3：项目共享只读记忆 */}
          {filteredProjectDocs.length > 0 ? (
            <div className="flex flex-col gap-0.5">
              <div className="flex items-center justify-between px-2 pb-1 text-2xs font-medium text-muted-foreground">
                <span>{pick({ zh: '项目记忆', en: 'Project memory' })}</span>
                <span className="font-mono tabular-nums">
                  {filteredProjectDocs.length}
                </span>
              </div>

              {filteredProjectDocs.map((doc) => {
                const docKey = `${doc.project}/${doc.slug}`;
                const itemKey: BotConfigMemoryItemKey = `project:${docKey}`;
                const selected = resolvedSelection === itemKey;
                return (
                  <button
                    key={docKey}
                    type="button"
                    data-testid={`project-memory-item-${doc.slug}`}
                    aria-current={selected ? 'true' : undefined}
                    onClick={() => {
                      selectFile(itemKey);
                    }}
                    className={cn(
                      'ello-press flex w-full cursor-pointer flex-col gap-0.5 rounded-[var(--radius-md)] px-2 py-2 text-left transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper shadow-[var(--shadow-sm)]'
                        : 'pointer-hover:hover:bg-foreground/[0.045]',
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
                      <span className="font-mono">{doc.project}</span>
                      <span aria-hidden="true">·</span>
                      <span className="truncate">{pick(doc.updatedAt)}</span>
                    </div>
                  </button>
                );
              })}
            </div>
          ) : null}
        </div>
      </aside>

      {/* 右侧全宽专注阅读与编辑视口 */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-paper">
        {/* 顶部待审批记忆草稿审批区（memory_candidate） */}
        {memoryCandidates.length > 0 ? (
          <div
            data-testid="memory-candidates-banner"
            className="flex flex-none flex-col gap-2 border-b border-border-subtle bg-paper-inset/60 px-5 py-3 @[840px]:px-8"
          >
            <div className="text-2xs font-medium text-muted-foreground">
              {pick({
                zh: `待审批记忆草稿 (${memoryCandidates.length})`,
                en: `Pending memory candidates (${memoryCandidates.length})`,
              })}
            </div>
            <div className="flex flex-col gap-2">
              {memoryCandidates.map((cand) => (
                <MemoryCandidateCard key={cand.inboxItemId} candidate={cand} />
              ))}
            </div>
          </div>
        ) : null}

        {resolvedSelection === 'soul' && soulContent !== undefined ? (
          <BotConfigSoulSection
            content={soulContent}
            initialMode={initialSoulMode}
            onSave={onSaveSoul}
            onLineCountChange={handleSoulLineCountChange}
          />
        ) : resolvedSelection === 'index' ? (
          <div
            data-testid="memory-index-panel"
            className="flex min-h-0 flex-1 flex-col overflow-hidden"
          >
            <div className="flex min-h-[44px] flex-none flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-5 py-1.5 @[840px]:px-8">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="font-mono text-sm font-semibold text-foreground">
                  MEMORY.md
                </span>
                <span
                  aria-hidden="true"
                  className="text-muted-foreground opacity-50"
                >
                  ·
                </span>
                <span className="truncate text-xs text-muted-foreground">
                  {lastTidiedLabel
                    ? pick(lastTidiedLabel)
                    : pick({
                        zh: `共 ${localFacts.length} 条事实索引`,
                        en: `${localFacts.length} indexed facts`,
                      })}
                </span>
              </div>

              <div className="flex shrink-0 items-center gap-1.5">
                {onRebuildMemory ? (
                  <button
                    type="button"
                    data-testid="memory-rebuild-btn"
                    onClick={() => {
                      void Promise.resolve(onRebuildMemory()).catch(
                        () => undefined,
                      );
                    }}
                    className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                  >
                    <RefreshCw aria-hidden="true" className="size-3" />
                    <span>{pick({ zh: '重建索引', en: 'Rebuild index' })}</span>
                  </button>
                ) : null}
                {onTidyMemory ? (
                  <button
                    type="button"
                    data-testid="memory-tidy-btn"
                    onClick={() => {
                      void Promise.resolve(onTidyMemory()).catch(
                        () => undefined,
                      );
                    }}
                    className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                  >
                    {pick({ zh: '整理索引', en: 'Tidy index' })}
                  </button>
                ) : null}
              </div>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto px-5 pt-4 pb-14 @[840px]:px-8">
              <div className="mx-auto flex max-w-[820px] flex-col gap-2">
                {tidyReceipt ? (
                  <div
                    role="status"
                    data-testid="memory-tidy-receipt"
                    className="mb-1 flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-border bg-paper-inset px-3 py-2 text-xs text-foreground"
                  >
                    <span className="inline-flex min-w-0 items-center gap-1.5">
                      <Sparkles
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-muted-foreground"
                      />
                      <span className="truncate">
                        {pick({
                          zh: `本次整理新增 ${tidyReceipt.addedCount} 条、更新 ${tidyReceipt.updatedCount} 条、清理 ${tidyReceipt.deletedCount} 条${tidyReceipt.skippedCount > 0 ? ` · 拦截 ${tidyReceipt.skippedCount} 条` : ''}`,
                          en: `Tidy added ${tidyReceipt.addedCount}, updated ${tidyReceipt.updatedCount}, removed ${tidyReceipt.deletedCount}${tidyReceipt.skippedCount > 0 ? ` · skipped ${tidyReceipt.skippedCount}` : ''}`,
                        })}
                      </span>
                    </span>
                    {onUndoTidyMemory ? (
                      <button
                        type="button"
                        data-testid="memory-tidy-undo-btn"
                        disabled={isUndoingTidy}
                        onClick={() => {
                          if (isUndoingTidy) return;
                          setIsUndoingTidy(true);
                          void Promise.resolve(
                            onUndoTidyMemory(tidyReceipt.runId),
                          )
                            .catch(() => undefined)
                            .finally(() => {
                              if (mountedRef.current) {
                                setIsUndoingTidy(false);
                              }
                            });
                        }}
                        className="ello-press inline-flex h-6 shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-2xs font-medium whitespace-nowrap text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-60 pointer-hover:hover:bg-foreground/[0.05]"
                      >
                        <RotateCcw aria-hidden="true" className="size-3" />
                        <span>
                          {pick({
                            zh: '撤销本次整理',
                            en: 'Undo tidy',
                          })}
                        </span>
                      </button>
                    ) : null}
                  </div>
                ) : null}
                {filteredFacts.length === 0 ? (
                  <div className="py-10 text-center text-xs text-muted-foreground">
                    {pick({
                      zh: '未找到匹配的记忆条目',
                      en: 'No matching facts',
                    })}
                  </div>
                ) : (
                  filteredFacts.map((fact) => {
                    const showFactDate = hasMeaningfulFactDate(fact.date);
                    return (
                      <div
                        key={fact.id}
                        data-testid={`memory-fact-${fact.id}`}
                        className="group flex flex-wrap items-baseline gap-x-3 gap-y-1 rounded-[var(--radius-sm)] border-b border-border-subtle px-2 py-2.5 transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] pointer-hover:hover:bg-foreground/[0.04]"
                      >
                        {showFactDate ? (
                          <span
                            data-testid={`memory-fact-date-${fact.id}`}
                            className="w-[82px] flex-none font-mono text-2xs text-muted-foreground tabular-nums"
                          >
                            {fact.date}
                          </span>
                        ) : null}
                        <span className="min-w-0 flex-1 text-sm leading-[1.55] text-foreground">
                          {pick(fact.text)}
                        </span>
                        <span className="shrink-0 rounded-[var(--radius-sm)] bg-paper-inset px-1.5 py-px text-2xs text-muted-foreground">
                          {pick(fact.source)}
                        </span>
                        <button
                          type="button"
                          data-testid={`memory-forget-${fact.id}`}
                          onClick={() => {
                            handleForget(fact.id);
                          }}
                          className="ello-press shrink-0 cursor-pointer rounded-[var(--radius-sm)] px-2 py-0.5 text-2xs text-muted-foreground opacity-100 transition-[opacity,background-color,color] duration-[120ms] ease-[var(--ease-out)] outline-none focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring @[720px]:opacity-0 @[720px]:group-focus-within:opacity-100 @[720px]:group-hover:opacity-100 pointer-hover:hover:bg-destructive/10 pointer-hover:hover:text-destructive"
                        >
                          {pick({ zh: '遗忘', en: 'Forget' })}
                        </button>
                      </div>
                    );
                  })
                )}
              </div>
            </div>
          </div>
        ) : activeTopic ? (
          <div
            data-testid="memory-topics-panel"
            className="flex min-h-0 flex-1 flex-col overflow-hidden"
          >
            <div className="flex min-h-[44px] flex-none flex-wrap items-center justify-between gap-2.5 border-b border-border-subtle px-5 py-2 @[840px]:px-8">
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
                {activeTopic.status && activeTopic.status !== 'active' ? (
                  <span
                    data-testid="topic-status-badge"
                    className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-border bg-paper-inset px-1.5 text-2xs font-medium text-muted-foreground"
                  >
                    {activeTopic.status === 'superseded'
                      ? pick({
                          zh: activeTopic.supersededBy
                            ? `已替代 → ${activeTopic.supersededBy}`
                            : '已替代',
                          en: activeTopic.supersededBy
                            ? `Superseded → ${activeTopic.supersededBy}`
                            : 'Superseded',
                        })
                      : pick({ zh: '已归档', en: 'Archived' })}
                  </span>
                ) : null}
                {(() => {
                  const trust = formatMemorySourceTrustLabel(
                    activeTopic.source,
                  );
                  return (
                    <span
                      data-testid="topic-source-badge"
                      className={cn(
                        'inline-flex h-5 items-center gap-1 rounded-[var(--radius-xs)] border px-1.5 text-2xs font-medium',
                        trust.untrusted
                          ? 'border-destructive/30 bg-destructive/10 text-destructive'
                          : 'border-foreground/[0.07] bg-paper-inset text-muted-foreground',
                      )}
                    >
                      {trust.untrusted ? (
                        <ShieldAlert
                          aria-hidden="true"
                          className="size-3 shrink-0"
                        />
                      ) : null}
                      <span>{pick(trust.label)}</span>
                    </span>
                  );
                })()}
                {!isArchivedTopic ? (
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
                ) : null}
                {activeTopic.status === 'archived' ||
                activeTopic.status === 'superseded' ? (
                  onRestoreTopicNote ? (
                    <button
                      type="button"
                      data-testid="topic-restore-btn"
                      onClick={() => {
                        void Promise.resolve(
                          onRestoreTopicNote(activeTopic.slug),
                        ).catch(() => undefined);
                      }}
                      className="ello-press inline-flex h-5 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] border border-border bg-paper px-2 text-2xs font-medium text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                    >
                      <RotateCcw aria-hidden="true" className="size-3" />
                      <span>{pick({ zh: '恢复', en: 'Restore' })}</span>
                    </button>
                  ) : null
                ) : onArchiveTopicNote ? (
                  <button
                    type="button"
                    data-testid="topic-archive-btn"
                    onClick={() => {
                      void Promise.resolve(
                        onArchiveTopicNote(activeTopic.slug),
                      ).catch(() => undefined);
                    }}
                    className="ello-press inline-flex h-5 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-2 text-2xs font-medium text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:text-foreground"
                  >
                    <Archive aria-hidden="true" className="size-3" />
                    <span>{pick({ zh: '归档', en: 'Archive' })}</span>
                  </button>
                ) : null}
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

              {!isArchivedTopic ? (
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
              ) : null}
            </div>

            {isArchivedTopic || topicMode === 'preview' ? (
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
          </div>
        ) : activeProjectDoc ? (
          <div
            data-testid="memory-project-panel"
            className="flex min-h-0 flex-1 flex-col overflow-hidden"
          >
            <div className="flex min-h-[44px] flex-none flex-wrap items-center justify-between gap-2.5 border-b border-border-subtle px-5 py-2 @[840px]:px-8">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="truncate font-mono text-xs text-muted-foreground">
                  {activeProjectDoc.project} /{' '}
                  <strong className="font-semibold text-foreground">
                    {activeProjectDoc.slug}
                  </strong>
                </span>
                <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-[7px] text-2xs font-medium text-muted-foreground">
                  {activeProjectDoc.writable && onSaveProjectMemory
                    ? pick({ zh: '共享可写', en: 'Shared (member)' })
                    : pick({ zh: '只读共享', en: 'Read-only shared' })}
                </span>
                {activeProjectDoc.source ? (
                  <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1.5 text-2xs font-medium text-muted-foreground">
                    {pick(
                      formatMemorySourceTrustLabel(activeProjectDoc.source)
                        .label,
                    )}
                  </span>
                ) : null}
                {activeProjectDoc.writable &&
                activeProjectDoc.projectId &&
                onArchiveProjectMemory ? (
                  <button
                    type="button"
                    data-testid="project-memory-archive-btn"
                    onClick={() => {
                      const pid = activeProjectDoc.projectId;
                      if (!pid) return;
                      void Promise.resolve(
                        onArchiveProjectMemory(pid, activeProjectDoc.slug),
                      ).catch(() => undefined);
                    }}
                    className="ello-press inline-flex h-5 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-2 text-2xs font-medium text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:text-foreground"
                  >
                    <Archive aria-hidden="true" className="size-3" />
                    <span>{pick({ zh: '归档', en: 'Archive' })}</span>
                  </button>
                ) : null}
              </div>

              {activeProjectDoc.writable &&
              activeProjectDoc.projectId &&
              onSaveProjectMemory ? (
                <div className="flex shrink-0 items-center gap-2">
                  <div
                    role="radiogroup"
                    aria-label={pick({
                      zh: '项目记忆模式',
                      en: 'Project memory mode',
                    })}
                    className="inline-flex items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
                  >
                    <button
                      type="button"
                      role="radio"
                      aria-checked={projectMode === 'preview'}
                      data-testid="project-memory-mode-preview"
                      onClick={() => {
                        setProjectMode('preview');
                      }}
                      className={cn(
                        'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        projectMode === 'preview'
                          ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                          : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                      )}
                    >
                      {pick({ zh: '预览', en: 'Preview' })}
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={projectMode === 'edit'}
                      data-testid="project-memory-mode-edit"
                      onClick={() => {
                        setProjectMode('edit');
                      }}
                      className={cn(
                        'ello-press inline-flex h-6 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        projectMode === 'edit'
                          ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                          : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                      )}
                    >
                      {pick({ zh: '编辑', en: 'Edit' })}
                    </button>
                  </div>

                  {projectMode === 'edit' || projectDirty ? (
                    <button
                      type="button"
                      data-testid="project-memory-save-btn"
                      disabled={isSavingProject}
                      onClick={commitProjectSave}
                      className={cn(
                        'ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-2.5 text-xs font-medium whitespace-nowrap outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        projectDirty
                          ? 'bg-primary text-primary-foreground'
                          : 'border border-foreground/[0.07] bg-paper-inset text-muted-foreground',
                      )}
                    >
                      <span>{pick({ zh: '保存', en: 'Save' })}</span>
                      <span aria-hidden="true" className="font-mono text-2xs">
                        ⌘S
                      </span>
                    </button>
                  ) : null}
                </div>
              ) : null}
            </div>
            {projectMode === 'edit' &&
            activeProjectDoc.writable &&
            onSaveProjectMemory ? (
              <textarea
                data-testid="project-memory-editor-textarea"
                aria-label={pick({
                  zh: '项目共享记忆编辑器',
                  en: 'Project memory editor',
                })}
                value={projectDraft}
                spellCheck={false}
                onKeyDown={handleProjectEditorKeyDown}
                onChange={(event) => {
                  setProjectDraft(event.target.value);
                }}
                className="h-full min-w-0 flex-1 resize-none border-0 bg-transparent px-5 pt-5 pb-12 font-mono text-xs leading-relaxed text-foreground outline-none @[840px]:px-7"
              />
            ) : (
              <div
                tabIndex={0}
                aria-label={pick({
                  zh: '项目共享记忆正文',
                  en: 'Project memory content',
                })}
                className="min-h-0 flex-1 overflow-y-auto px-5 pt-6 pb-14 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset @[840px]:px-9 @[840px]:pt-7"
              >
                <BotConfigMarkdownView
                  content={projectDraft}
                  anchorPrefix="proj-sec"
                />
              </div>
            )}
          </div>
        ) : (
          <div className="flex flex-1 items-center justify-center p-8 text-xs text-muted-foreground">
            {pick({ zh: '暂无文档可展示', en: 'No documents available' })}
          </div>
        )}
      </div>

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
