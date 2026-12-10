import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';

import { ComposerActionButton } from './ComposerActionButton';
import { ComposerEditor, type ComposerEditorHandle } from './ComposerEditor';
import { ComposerCard, ComposerFrame, ComposerToolbar } from './ComposerShell';
import { ComposerSuggestPopover } from './ComposerSuggestPopover';
import { suggestOptionDomId } from './flyout-position';
import { GroupRepliesPopover } from './GroupRepliesPopover';

import { usePaneActive } from '@/components/layouts';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import {
  buildTriSuggestItems,
  type ComposerChatRef,
  type ComposerGroupRepliesConfig,
  type ComposerSegment,
  type ComposerSkill,
  type ComposerSuggestItem,
  type ComposerTriggerMatch,
  type SerializedComposerMessage,
} from '@/lib/composer';
import {
  EMPTY_COMPOSER_DRAFT as EMPTY_DRAFT,
  getComposerDraftsState,
  useComposerDraft,
  useComposerDraftsActions,
} from '@/store/composer-drafts';
import { useSendKeyMode } from '@/store/prefs';

const EMPTY_FILES: readonly string[] = [];
const EMPTY_SKILLS: readonly ComposerSkill[] = [];
const EMPTY_PROVIDER_COMMANDS: readonly never[] = [];
const EMPTY_CHATS_BY_BOT: ReadonlyMap<string, readonly ComposerChatRef[]> =
  new Map();
const EMPTY_ATTACHMENTS = [] as const;

export interface GroupComposerSubmitMeta {
  segments: readonly ComposerSegment[];
  mentionedBotIds: readonly string[];
}

export interface GroupComposerProps {
  /** 群聊 ID（用于隔离草稿存储键 `group:${groupId}`）。 */
  groupId: string;
  /** 可选自定义草稿键覆盖（默认 `group:${groupId}`）。 */
  draftKeyOverride?: string;
  /** 当前群聊成员 Bot（仅支持 `@成员` 补全，绝不混入单聊 `/` 命令、文件或跨会话钻取）。 */
  members: readonly Bot[];
  /** 群聊回复路由配置（`GroupRepliesPopover`）。 */
  groupReplies: ComposerGroupRepliesConfig;
  /** 当前群聊中用户发送过的历史消息，供空输入态 ↑/↓ 翻阅。 */
  history?: readonly string[];
  disabled?: boolean;
  flush?: boolean;
  placeholder?: string;
  busy?: boolean;
  onSubmit: (text: string, meta?: GroupComposerSubmitMeta) => void;
}

/**
 * 群聊专属组合变体（Wave 3 显式变体拆分）：
 * - 严格只装配：Tiptap 编辑器 + `@成员` 补全 + `GroupRepliesPopover` + 发送按钮；
 * - 彻底移除群聊端静默丢弃的附件上传、单聊 `/` 指令、`ModelPicker`、权限菜单与工作目录条。
 */
export function GroupComposer({
  groupId,
  draftKeyOverride,
  members,
  groupReplies,
  history = [],
  disabled = false,
  flush = false,
  placeholder,
  busy = false,
  onSubmit,
}: GroupComposerProps) {
  const key = draftKeyOverride ?? `group:${groupId}`;
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const sendKeyMode = useSendKeyMode();
  const suggestOptionPrefix = useId();

  const draft = useComposerDraft(key);
  const setDraft = useComposerDraftsActions().setDraft;
  const clearDraft = useComposerDraftsActions().clearDraft;

  const composerCardRef = useRef<HTMLDivElement>(null);
  const editorRef = useRef<ComposerEditorHandle>(null);
  const browsing = useRef<{ index: number; saved: string } | null>(null);
  const prevKeyRef = useRef(key);
  const lastEditorPlainTextRef = useRef(draft.text);
  const lastEditorSegmentsRef = useRef<readonly ComposerSegment[] | undefined>(
    draft.segments,
  );

  const [serialized, setSerialized] = useState<SerializedComposerMessage>(
    () => ({
      segments: draft.segments ?? [],
      plainText: draft.text,
      mentionedBotIds: [],
      hasContent:
        (draft.segments?.length ?? 0) > 0 || draft.text.trim().length > 0,
    }),
  );
  const [focusModality, setFocusModality] = useState<'pointer' | 'keyboard'>(
    'pointer',
  );
  const [trigger, setTrigger] = useState<ComposerTriggerMatch | null>(null);
  const triggerRef = useRef<ComposerTriggerMatch | null>(trigger);
  triggerRef.current = trigger;
  const [suggestIndex, setSuggestIndex] = useState(0);

  // 切页失活时自动收起 @ 补全弹窗
  useEffect(() => {
    if (!paneActive) {
      triggerRef.current = null;
      setTrigger(null);
    }
  }, [paneActive]);

  // 切群时同步草稿并聚焦
  useEffect(() => {
    if (prevKeyRef.current !== key) {
      prevKeyRef.current = key;
      const nextDraft = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
      lastEditorPlainTextRef.current = nextDraft.text;
      lastEditorSegmentsRef.current = nextDraft.segments;
      if (nextDraft.segments && nextDraft.segments.length > 0) {
        editorRef.current?.setSegments(nextDraft.segments);
      } else {
        editorRef.current?.setPlainText(nextDraft.text);
      }
      triggerRef.current = null;
      setTrigger(null);
      setSuggestIndex(0);
    }
    editorRef.current?.focus();
    browsing.current = null;
  }, [key]);

  const handleEditorChange = useCallback(
    (next: SerializedComposerMessage, source: 'user' | 'programmatic') => {
      if (source === 'user') browsing.current = null;
      lastEditorPlainTextRef.current = next.plainText;
      lastEditorSegmentsRef.current = next.segments;
      setSerialized(next);
      const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
      setDraft(key, {
        ...current,
        text: next.plainText,
        segments: next.segments,
      });
    },
    [key, setDraft],
  );

  // 群聊仅响应 `@` 成员触发，彻底屏蔽 `/` 单聊命令与 `$` 技能弹窗
  const handleTriggerChange = useCallback(
    (match: ComposerTriggerMatch | null) => {
      const mentionOnly = match?.kind === 'mention' ? match : null;
      const prev = triggerRef.current;
      triggerRef.current = mentionOnly;
      setTrigger(mentionOnly);
      if (!mentionOnly) return;
      if (prev?.query !== mentionOnly.query) {
        setSuggestIndex(0);
      }
    },
    [],
  );

  const suggestItems = useMemo(
    () =>
      trigger?.kind === 'mention'
        ? buildTriSuggestItems({
            kind: 'mention',
            query: trigger.query,
            engine: 'claude',
            bots: members,
            filePaths: EMPTY_FILES,
            skills: EMPTY_SKILLS,
            providerCommands: EMPTY_PROVIDER_COMMANDS,
            chatsByBot: EMPTY_CHATS_BY_BOT,
            drillBotId: null,
            isDocumentStart: trigger.isDocumentStart,
          }).filter((item) => item.kind === 'bot')
        : [],
    [members, trigger],
  );

  const suggestVisible = trigger?.kind === 'mention' && suggestItems.length > 0;
  const safeSuggestIndex =
    suggestItems.length > 0 ? suggestIndex % suggestItems.length : 0;
  const activeSuggestOptionId =
    suggestVisible && suggestItems.length > 0
      ? suggestOptionDomId(suggestOptionPrefix, safeSuggestIndex)
      : undefined;

  const handleSelectSuggest = useCallback((item: ComposerSuggestItem) => {
    if (item.kind !== 'bot') return;
    const activeTrigger = triggerRef.current;
    triggerRef.current = null;
    setTrigger(null);
    setSuggestIndex(0);
    const attrs = {
      kind: 'bot_mention' as const,
      id: item.bot.id,
      label: item.bot.handle,
      botId: item.bot.id,
      handle: item.bot.handle,
    };
    if (activeTrigger) {
      editorRef.current?.replaceRangeWithToken(
        activeTrigger.from,
        activeTrigger.to,
        attrs,
      );
    } else {
      editorRef.current?.insertToken(attrs);
    }
  }, []);

  const submitCurrent = useCallback(() => {
    const currentDoc = editorRef.current?.getSerialized() ?? serialized;
    if (!currentDoc.hasContent || busy || disabled) return;
    onSubmit(currentDoc.plainText, {
      segments: currentDoc.segments,
      mentionedBotIds: currentDoc.mentionedBotIds,
    });
    editorRef.current?.clear();
    clearDraft(key);
    browsing.current = null;
  }, [busy, clearDraft, disabled, key, onSubmit, serialized]);

  const handleEditorKeyDown = useCallback(
    (event: KeyboardEvent): boolean => {
      const mod = event.metaKey || event.ctrlKey;

      if (suggestVisible) {
        if (event.key === 'ArrowDown') {
          event.preventDefault();
          if (suggestItems.length > 0) {
            setSuggestIndex((prev) => (prev + 1) % suggestItems.length);
          }
          return true;
        }
        if (event.key === 'ArrowUp') {
          event.preventDefault();
          if (suggestItems.length > 0) {
            setSuggestIndex(
              (prev) => (prev - 1 + suggestItems.length) % suggestItems.length,
            );
          }
          return true;
        }
        if (event.key === 'Enter' && mod && !event.shiftKey) {
          event.preventDefault();
          triggerRef.current = null;
          setTrigger(null);
          return true;
        }
        if (
          (event.key === 'Enter' && !event.shiftKey && !mod) ||
          event.key === 'Tab'
        ) {
          const picked = suggestItems[safeSuggestIndex];
          if (picked) {
            event.preventDefault();
            handleSelectSuggest(picked);
            return true;
          }
        }
        if (event.key === 'Escape') {
          event.preventDefault();
          triggerRef.current = null;
          setTrigger(null);
          return true;
        }
      }

      if (sendKeyMode === 'cmd-enter') {
        if (event.key === 'Enter' && mod && !event.shiftKey) {
          event.preventDefault();
          submitCurrent();
          return true;
        }
        if (event.key === 'Enter' && !mod) {
          event.preventDefault();
          editorRef.current?.insertNewline();
          return true;
        }
      } else {
        if (event.key === 'Enter' && event.shiftKey) {
          event.preventDefault();
          editorRef.current?.insertNewline();
          return true;
        }
        if (event.key === 'Enter' && !event.shiftKey) {
          event.preventDefault();
          submitCurrent();
          return true;
        }
      }

      if (
        (event.key === 'ArrowUp' || event.key === 'ArrowDown') &&
        !event.shiftKey &&
        !event.altKey &&
        !mod &&
        history.length > 0
      ) {
        const state = browsing.current;
        const currentText = editorRef.current?.getSerialized().plainText ?? '';
        if (!state && (currentText !== '' || event.key === 'ArrowDown')) {
          return false;
        }
        event.preventDefault();
        const index = state
          ? state.index + (event.key === 'ArrowUp' ? -1 : 1)
          : history.length - 1;
        if (index >= history.length) {
          editorRef.current?.setPlainText(state?.saved ?? '');
          browsing.current = null;
          return true;
        }
        const clamped = Math.max(0, index);
        const entry = history[clamped];
        if (entry === undefined) return false;
        browsing.current = {
          index: clamped,
          saved: state?.saved ?? currentText,
        };
        editorRef.current?.setPlainText(entry);
        return true;
      }

      return false;
    },
    [
      handleSelectSuggest,
      history,
      safeSuggestIndex,
      sendKeyMode,
      submitCurrent,
      suggestItems,
      suggestVisible,
    ],
  );

  const canSend = serialized.hasContent && !busy && !disabled;

  return (
    <ComposerFrame flush={flush} disabled={disabled}>
      <ComposerCard
        cardRef={composerCardRef}
        focusModality={focusModality}
        disabled={disabled}
        onPointerDownCapture={() => {
          setFocusModality('pointer');
        }}
        onKeyDownCapture={(event) => {
          if (event.key === 'Tab') {
            setFocusModality('keyboard');
          }
        }}
      >
        {suggestVisible && (
          <ComposerSuggestPopover
            kind="mention"
            engine="claude"
            items={suggestItems}
            activeIndex={safeSuggestIndex}
            drillBot={null}
            anchorRef={composerCardRef}
            optionIdPrefix={suggestOptionPrefix}
            onHover={setSuggestIndex}
            onSelect={handleSelectSuggest}
            onDrillBot={() => undefined}
            onExitDrill={() => undefined}
          />
        )}

        <div className="px-3 pt-2.5 pb-1.5">
          <ComposerEditor
            ref={editorRef}
            disabled={disabled}
            ariaLabel={t('composer.inputLabel')}
            placeholder={placeholder ?? t('group.roomComposerPlaceholder')}
            initialText={draft.text}
            initialSegments={draft.segments}
            bots={members}
            attachments={EMPTY_ATTACHMENTS}
            activeDescendantId={activeSuggestOptionId}
            suggestOpen={suggestVisible}
            filePaths={EMPTY_FILES}
            skills={EMPTY_SKILLS}
            providerCommands={EMPTY_PROVIDER_COMMANDS}
            chatsByBot={EMPTY_CHATS_BY_BOT}
            engine="claude"
            onChange={handleEditorChange}
            onTriggerChange={handleTriggerChange}
            onKeyDown={handleEditorKeyDown}
            onPasteFiles={() => undefined}
            onFocusChange={() => {
              /* 焦点环由 CSS :has(:focus-visible) 控制 */
            }}
          />
        </div>

        <ComposerToolbar>
          <GroupRepliesPopover
            members={groupReplies.members}
            value={groupReplies.value}
            disabled={disabled}
            onChange={groupReplies.onChange}
            defaultOpen={groupReplies.defaultOpen}
          />

          <div className="ello-composer-toolbar-right ml-auto flex shrink-0 items-center gap-1">
            <ComposerActionButton
              running={false}
              hasContent={serialized.hasContent}
              canSend={canSend}
              followUpMode="steer"
              sendKeyMode={sendKeyMode}
              onSend={submitCurrent}
              onStop={() => undefined}
            />
          </div>
        </ComposerToolbar>
      </ComposerCard>
    </ComposerFrame>
  );
}
