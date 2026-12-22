import type { JSONContent } from '@tiptap/core';
import Document from '@tiptap/extension-document';
import History from '@tiptap/extension-history';
import Paragraph from '@tiptap/extension-paragraph';
import Text from '@tiptap/extension-text';
import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { EditorContent, ReactNodeViewRenderer, useEditor } from '@tiptap/react';
import {
  forwardRef,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
} from 'react';

import {
  ComposerBotsProvider,
  ComposerImageProvider,
} from './composer-bots-context';
import { ComposerTokenView } from './ComposerTokenView';
import { computeDragScrollDelta } from './drag-scroll';
import './composer.css';

import type { Bot, HarnessId, SlashCommandSpec } from '@/lib/api';
import {
  COMPOSER_TOKEN_NODE_NAME,
  ComposerTokenNode,
  findComposerTriTrigger,
  normalizePastedSegmentSpacing,
  parsePlainTextToSegments,
  plainTextToTiptapContent,
  segmentsToInlineTiptapNodes,
  segmentsToTiptapContent,
  segmentToPlainText,
  serializeComposerDoc,
  tokenAttrsToSegment,
  type ComposerChatRef,
  type ComposerSegment,
  type ComposerSkill,
  type ComposerTokenAttrs,
  type ComposerTriggerMatch,
  type SerializedComposerMessage,
} from '@/lib/composer';
import type { Attachment } from '@/store/composer-drafts';

/** 命令式暴露给 Composer 外层的编辑器控制句柄。 */
export interface ComposerEditorHandle {
  focus: () => void;
  clear: () => void;
  setPlainText: (text: string) => void;
  setSegments: (segments: readonly ComposerSegment[]) => void;
  insertToken: (attrs: ComposerTokenAttrs) => void;
  insertImageRefToken: (attachmentId: string) => void;
  removeImageRefTokens: (attachmentId: string) => void;
  removeMissingImageRefTokens: (liveAttachmentIds: ReadonlySet<string>) => void;
  focusFirstMissingImageRef: (
    liveAttachmentIds: ReadonlySet<string>,
  ) => boolean;
  replaceRangeWithToken: (
    from: number,
    to: number,
    attrs: ComposerTokenAttrs,
  ) => void;
  insertNewline: () => void;
  getSerialized: () => SerializedComposerMessage;
}

export interface ComposerEditorProps {
  /** 分屏副面板中使用：不绑定全局 `#composer` ID。 */
  isSplitPane?: boolean;
  /** 禁用输入（例如 0 Bot 冷启动态）。 */
  disabled?: boolean;
  ariaLabel: string;
  placeholder: string;
  initialText?: string;
  initialSegments?: readonly ComposerSegment[];
  bots: readonly Bot[];
  attachments?: readonly Attachment[];
  onReattachImage?: (attachmentId: string) => void;
  activeDescendantId?: string;
  suggestOpen?: boolean;
  /** 用于粘贴纯文本自动解析 `@file`、`/` 命令与 `#chat` 的上下文目录。 */
  filePaths?: readonly string[];
  skills?: readonly ComposerSkill[];
  providerCommands?: readonly SlashCommandSpec[];
  chatsByBot?: ReadonlyMap<string, readonly ComposerChatRef[]>;
  engine?: HarnessId;
  onChange: (
    serialized: SerializedComposerMessage,
    source: 'user' | 'programmatic',
  ) => void;
  onTriggerChange: (match: ComposerTriggerMatch | null) => void;
  onKeyDown: (event: KeyboardEvent) => boolean;
  onFocusChange: (focused: boolean) => void;
  onPasteFiles: (files: readonly File[]) => void;
}

const RichTokenNode = ComposerTokenNode.extend({
  addNodeView() {
    return ReactNodeViewRenderer(ComposerTokenView);
  },
});

function isComposerDocEmpty(doc: ProseMirrorNode): boolean {
  if (doc.childCount > 1) return false;
  const first = doc.firstChild;
  return !first || first.childCount === 0;
}

function nextCharIsWhitespace(doc: ProseMirrorNode, pos: number): boolean {
  const safePos = Math.max(0, Math.min(pos, doc.content.size));
  const after = doc.resolve(safePos).nodeAfter;
  if (!after || !after.isText || !after.text) return false;
  return /^\s/.test(after.text);
}

function detectTriggerFromEditor(
  editor: ReturnType<typeof useEditor>,
  activeBotNames: readonly string[],
): ComposerTriggerMatch | null {
  const { selection } = editor.state;
  if (!selection.empty) return null;
  const { $from } = selection;
  if (!$from.parent.isTextblock) return null;
  const textBefore = $from.parent.textBetween(
    0,
    $from.parentOffset,
    undefined,
    '\uFFFC',
  );
  const hasPrecedingBlocks = $from.index(0) > 0;
  return findComposerTriTrigger(
    textBefore,
    $from.start(),
    hasPrecedingBlocks,
    activeBotNames,
  );
}

/**
 * 基于极简 MIT Tiptap / ProseMirror 内核的富文本输入框：
 * 支持内联有序原子块、单键整删、三触发器光标跟踪与中文 IME 组字保护。
 */
export const ComposerEditor = forwardRef<
  ComposerEditorHandle,
  ComposerEditorProps
>(function ComposerEditor(
  {
    isSplitPane = false,
    disabled = false,
    ariaLabel,
    placeholder,
    initialText = '',
    initialSegments,
    bots,
    attachments = [],
    onReattachImage,
    activeDescendantId,
    suggestOpen = false,
    filePaths,
    skills,
    providerCommands,
    chatsByBot,
    engine = 'claude',
    onChange,
    onTriggerChange,
    onKeyDown,
    onFocusChange,
    onPasteFiles,
  },
  ref,
) {
  const botsRef = useRef(bots);
  const filePathsRef = useRef(filePaths);
  const skillsRef = useRef(skills);
  const providerCommandsRef = useRef(providerCommands);
  const chatsByBotRef = useRef(chatsByBot);
  const engineRef = useRef(engine);
  const onChangeRef = useRef(onChange);
  const onTriggerRef = useRef(onTriggerChange);
  const onKeyDownRef = useRef(onKeyDown);
  const onFocusRef = useRef(onFocusChange);
  const onPasteFilesRef = useRef(onPasteFiles);
  const composingRef = useRef(false);
  const [composing, setComposing] = useState(false);

  botsRef.current = bots;
  filePathsRef.current = filePaths;
  skillsRef.current = skills;
  providerCommandsRef.current = providerCommands;
  chatsByBotRef.current = chatsByBot;
  engineRef.current = engine;
  onChangeRef.current = onChange;
  onTriggerRef.current = onTriggerChange;
  onKeyDownRef.current = onKeyDown;
  onFocusRef.current = onFocusChange;
  onPasteFilesRef.current = onPasteFiles;

  const initialContent = useMemo(() => {
    if (initialSegments && initialSegments.length > 0) {
      return segmentsToTiptapContent(initialSegments);
    }
    return plainTextToTiptapContent(initialText);
    // 仅初始化编辑器文档一次；后续草稿切换通过命令式句柄更新。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const [isEmpty, setIsEmpty] = useState(
    () =>
      !(initialSegments && initialSegments.length > 0) &&
      initialText.length === 0,
  );

  const extensions = useMemo(
    () => [Document, Paragraph, Text, History, RichTokenNode],
    [],
  );

  const editor = useEditor({
    extensions,
    editable: !disabled,
    content: initialContent,
    immediatelyRender: true,
    editorProps: {
      attributes: {
        ...(isSplitPane ? {} : { id: 'composer' }),
        role: 'textbox',
        'aria-multiline': 'true',
        ...(disabled ? { 'aria-disabled': 'true' } : {}),
        'aria-label': ariaLabel,
        'aria-placeholder': placeholder,
        'data-testid': 'composer-editor',
        class:
          'ello-composer-editor w-full py-1 text-base leading-[1.57] text-foreground',
      },
      handleScrollToSelection: () =>
        typeof Range === 'undefined' ||
        typeof Range.prototype.getClientRects !== 'function',
      clipboardTextSerializer: (slice) => {
        const parts: string[] = [];
        slice.content.forEach((node, _offset, index) => {
          if (index > 0 && node.isBlock) parts.push('\n');
          if (node.type.name === COMPOSER_TOKEN_NODE_NAME) {
            const seg = tokenAttrsToSegment(node.attrs);
            parts.push(seg ? segmentToPlainText(seg) : '');
          } else if (node.isText) {
            parts.push(node.text ?? '');
          } else {
            node.forEach((child) => {
              if (child.isText) {
                parts.push(child.text ?? '');
              } else if (child.type.name === COMPOSER_TOKEN_NODE_NAME) {
                const seg = tokenAttrsToSegment(child.attrs);
                parts.push(seg ? segmentToPlainText(seg) : '');
              } else if (child.type.name === 'hardBreak') {
                parts.push('\n');
              }
            });
          }
        });
        return parts.join('');
      },
      handlePaste: (_view, event) => {
        const files = [...(event.clipboardData?.files ?? [])];
        if (files.length > 0) {
          event.preventDefault();
          onPasteFilesRef.current(files);
          return true;
        }
        const html = event.clipboardData?.getData('text/html') ?? '';
        if (html.includes('data-composer-token')) {
          return false;
        }
        const plain = event.clipboardData?.getData('text/plain') ?? '';
        if (!plain) return false;

        const segments = parsePlainTextToSegments(plain, {
          bots: botsRef.current,
          filePaths: filePathsRef.current,
          skills: skillsRef.current,
          providerCommands: providerCommandsRef.current,
          chatsByBot: chatsByBotRef.current,
          engine: engineRef.current,
        });
        if (!segments.some((seg) => seg.type !== 'text')) {
          return false;
        }

        const active = editorRef.current;
        if (active.isDestroyed) return false;
        event.preventDefault();

        const hasFollowingWhitespace = nextCharIsWhitespace(
          active.state.doc,
          active.state.selection.to,
        );
        const spacedSegments = normalizePastedSegmentSpacing(
          segments,
          !hasFollowingWhitespace,
        );
        const isMultiLine = plain.includes('\n') || plain.includes('\r');
        const content = isMultiLine
          ? (segmentsToTiptapContent(spacedSegments).content ?? [])
          : segmentsToInlineTiptapNodes(spacedSegments);

        active.chain().focus().insertContent(content).run();
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onTriggerRef.current(null);
        return true;
      },
      handleDOMEvents: {
        mousedown: () => typeof document.elementFromPoint !== 'function',
        compositionstart: () => {
          composingRef.current = true;
          setComposing(true);
          return false;
        },
        compositionend: (view) => {
          composingRef.current = false;
          setComposing(false);
          // 组字完成后补检触发器（例如输入法直接上屏 `@`/`$`/`/`）。
          queueMicrotask(() => {
            if (!view.isDestroyed && !editorRef.current.isDestroyed) {
              setIsEmpty(isComposerDocEmpty(editorRef.current.state.doc));
              onTriggerRef.current(
                detectTriggerFromEditor(
                  editorRef.current,
                  botsRef.current.map((b) => b.name),
                ),
              );
            }
          });
          return false;
        },
      },
      handleKeyDown: (view, event) => {
        if (
          composingRef.current ||
          view.composing ||
          event.isComposing ||
          event.key === 'Process'
        ) {
          return false;
        }
        return onKeyDownRef.current(event);
      },
    },
    onUpdate: ({ editor: active }) => {
      setIsEmpty(isComposerDocEmpty(active.state.doc));
      const serialized = serializeComposerDoc(active.state.doc);
      onChangeRef.current(serialized, 'user');
      if (!composingRef.current && !active.view.composing) {
        onTriggerRef.current(
          detectTriggerFromEditor(
            active,
            botsRef.current.map((b) => b.name),
          ),
        );
      }
    },
    onSelectionUpdate: ({ editor: active }) => {
      if (!composingRef.current && !active.view.composing) {
        onTriggerRef.current(
          detectTriggerFromEditor(
            active,
            botsRef.current.map((b) => b.name),
          ),
        );
      }
    },
    onFocus: () => {
      onFocusRef.current(true);
    },
    onBlur: () => {
      onFocusRef.current(false);
      onTriggerRef.current(null);
    },
  });

  const editorRef = useRef(editor);
  editorRef.current = editor;

  // 禁用态变化时才切换 editable（避免每次 aria-activedescendant 变更都重入 ProseMirror 事务）
  useEffect(() => {
    if (editor.isDestroyed) return;
    if (editor.isEditable !== !disabled) {
      editor.setEditable(!disabled, false);
    }
    if (disabled) {
      editor.view.dom.setAttribute('aria-disabled', 'true');
    } else {
      editor.view.dom.removeAttribute('aria-disabled');
    }
  }, [editor, disabled]);

  // 左键拖拽选区靠近或越过 `.ello-composer-editor` 滚动容器上下边缘时平滑 RAF 自动滚屏；
  // 松开左键、失焦或组件卸载时严格移除全部全局监听与 RAF，绝不干扰正常点击与 IME 组字。
  useEffect(() => {
    if (editor.isDestroyed) return;
    const scrollEl = editor.view.dom;
    let dragging = false;
    let activePointerId: number | null = null;
    let startClientY = 0;
    let lastClientY = 0;
    let movedBeyondClick = false;
    let rafId: number | null = null;

    const cancelRaf = () => {
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
        rafId = null;
      }
    };

    const stopDrag = () => {
      if (!dragging) return;
      dragging = false;
      activePointerId = null;
      movedBeyondClick = false;
      cancelRaf();
      window.removeEventListener('pointermove', handlePointerMove);
      window.removeEventListener('pointerup', handlePointerEnd);
      window.removeEventListener('pointercancel', handlePointerEnd);
      window.removeEventListener('blur', stopDrag);
    };

    const stepAutoScroll = () => {
      rafId = null;
      if (!dragging || editor.isDestroyed) {
        stopDrag();
        return;
      }
      const delta = computeDragScrollDelta({
        clientY: lastClientY,
        rect: scrollEl.getBoundingClientRect(),
        scrollHeight: scrollEl.scrollHeight,
        clientHeight: scrollEl.clientHeight,
      });
      if (delta === 0) return;
      const maxScrollTop = Math.max(
        0,
        scrollEl.scrollHeight - scrollEl.clientHeight,
      );
      const nextScrollTop = Math.max(
        0,
        Math.min(maxScrollTop, scrollEl.scrollTop + delta),
      );
      if (nextScrollTop !== scrollEl.scrollTop) {
        scrollEl.scrollTop = nextScrollTop;
      }
      rafId = window.requestAnimationFrame(stepAutoScroll);
    };

    const handlePointerMove = (event: PointerEvent) => {
      if (!dragging) return;
      if (activePointerId !== null && event.pointerId !== activePointerId) {
        return;
      }
      if ((event.buttons & 1) === 0) {
        stopDrag();
        return;
      }
      lastClientY = event.clientY;
      if (!movedBeyondClick && Math.abs(event.clientY - startClientY) > 2) {
        movedBeyondClick = true;
      }
      if (!movedBeyondClick) return;
      const delta = computeDragScrollDelta({
        clientY: lastClientY,
        rect: scrollEl.getBoundingClientRect(),
        scrollHeight: scrollEl.scrollHeight,
        clientHeight: scrollEl.clientHeight,
      });
      if (delta !== 0) {
        if (rafId === null) {
          rafId = window.requestAnimationFrame(stepAutoScroll);
        }
      } else {
        cancelRaf();
      }
    };

    const handlePointerEnd = (event: PointerEvent) => {
      if (activePointerId !== null && event.pointerId !== activePointerId) {
        return;
      }
      stopDrag();
    };

    const handlePointerDown = (event: PointerEvent) => {
      if (event.button !== 0 || event.pointerType === 'touch') return;
      if (composingRef.current || editor.view.composing) return;
      stopDrag();
      dragging = true;
      activePointerId = event.pointerId;
      startClientY = event.clientY;
      lastClientY = event.clientY;
      movedBeyondClick = false;
      window.addEventListener('pointermove', handlePointerMove, {
        passive: true,
      });
      window.addEventListener('pointerup', handlePointerEnd);
      window.addEventListener('pointercancel', handlePointerEnd);
      window.addEventListener('blur', stopDrag);
    };

    scrollEl.addEventListener('pointerdown', handlePointerDown);
    return () => {
      scrollEl.removeEventListener('pointerdown', handlePointerDown);
      stopDrag();
    };
  }, [editor]);

  // 语言、占位符文案与无障碍活动项同步。
  useEffect(() => {
    if (editor.isDestroyed) return;
    editor.view.dom.setAttribute('aria-label', ariaLabel);
    editor.view.dom.setAttribute('aria-placeholder', placeholder);
    if (suggestOpen && activeDescendantId) {
      editor.view.dom.setAttribute('aria-activedescendant', activeDescendantId);
    } else {
      editor.view.dom.removeAttribute('aria-activedescendant');
    }
  }, [editor, ariaLabel, placeholder, suggestOpen, activeDescendantId]);

  useImperativeHandle(
    ref,
    () => ({
      focus: () => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        // 直接同步聚焦 ProseMirror 视图，避免 Tiptap commands.focus() 内部 requestAnimationFrame
        // 延迟抢焦导致挂载首帧内点开的 Popover（如 Replies / ModelPicker）被 DismissableLayer 立即关闭。
        try {
          active.commands.setTextSelection(active.state.doc.content.size);
          active.view.focus();
        } catch {
          active.commands.focus('end');
        }
      },
      clear: () => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        active.commands.setContent(plainTextToTiptapContent(''), {
          emitUpdate: false,
        });
        setIsEmpty(true);
        onChangeRef.current(
          serializeComposerDoc(active.state.doc),
          'programmatic',
        );
        onTriggerRef.current(null);
      },
      setPlainText: (text: string) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        active.commands.setContent(plainTextToTiptapContent(text), {
          emitUpdate: false,
        });
        active.commands.focus('end');
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onChangeRef.current(
          serializeComposerDoc(active.state.doc),
          'programmatic',
        );
        onTriggerRef.current(
          detectTriggerFromEditor(
            active,
            botsRef.current.map((b) => b.name),
          ),
        );
      },
      setSegments: (segments: readonly ComposerSegment[]) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        active.commands.setContent(segmentsToTiptapContent(segments), {
          emitUpdate: false,
        });
        active.commands.focus('end');
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onChangeRef.current(
          serializeComposerDoc(active.state.doc),
          'programmatic',
        );
        onTriggerRef.current(null);
      },
      insertToken: (attrs: ComposerTokenAttrs) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        const { to } = active.state.selection;
        const hasTrailingSpace = nextCharIsWhitespace(active.state.doc, to);
        const nodes: JSONContent[] = hasTrailingSpace
          ? [{ type: COMPOSER_TOKEN_NODE_NAME, attrs }]
          : [
              { type: COMPOSER_TOKEN_NODE_NAME, attrs },
              { type: 'text', text: ' ' },
            ];
        active.chain().focus().insertContent(nodes).run();
        if (hasTrailingSpace) {
          const nextPos = Math.min(
            active.state.selection.to + 1,
            active.state.doc.content.size,
          );
          active.commands.setTextSelection(nextPos);
        }
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onTriggerRef.current(null);
      },
      insertImageRefToken: (attachmentId: string) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        const attrs: ComposerTokenAttrs = {
          kind: 'image_ref',
          id: attachmentId,
          label: 'Image',
          attachmentId,
        };
        const isCurrentlyFocused = active.isFocused;
        if (!isCurrentlyFocused) {
          active.commands.focus('end');
        }
        const { to } = active.state.selection;
        const hasTrailingSpace = nextCharIsWhitespace(active.state.doc, to);
        const nodes: JSONContent[] = hasTrailingSpace
          ? [{ type: COMPOSER_TOKEN_NODE_NAME, attrs }]
          : [
              { type: COMPOSER_TOKEN_NODE_NAME, attrs },
              { type: 'text', text: ' ' },
            ];
        active.chain().focus().insertContent(nodes).run();
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onTriggerRef.current(null);
      },
      removeImageRefTokens: (attachmentId: string) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        const { state } = active;
        const ranges: Array<{ from: number; to: number }> = [];
        state.doc.descendants((node, pos) => {
          if (
            node.type.name === COMPOSER_TOKEN_NODE_NAME &&
            node.attrs.kind === 'image_ref'
          ) {
            const nodeAttId =
              (typeof node.attrs.attachmentId === 'string' &&
                node.attrs.attachmentId) ||
              (typeof node.attrs.id === 'string' ? node.attrs.id : '');
            if (nodeAttId === attachmentId) {
              ranges.push({ from: pos, to: pos + node.nodeSize });
            }
          }
        });
        if (ranges.length === 0) return;
        const tr = state.tr;
        for (let i = ranges.length - 1; i >= 0; i -= 1) {
          const range = ranges[i];
          if (range) tr.delete(range.from, range.to);
        }
        active.view.dispatch(tr);
        setIsEmpty(isComposerDocEmpty(active.state.doc));
      },
      removeMissingImageRefTokens: (liveAttachmentIds: ReadonlySet<string>) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        const { state } = active;
        const ranges: Array<{ from: number; to: number }> = [];
        state.doc.descendants((node, pos) => {
          if (
            node.type.name === COMPOSER_TOKEN_NODE_NAME &&
            node.attrs.kind === 'image_ref'
          ) {
            const nodeAttId =
              (typeof node.attrs.attachmentId === 'string' &&
                node.attrs.attachmentId) ||
              (typeof node.attrs.id === 'string' ? node.attrs.id : '');
            if (!liveAttachmentIds.has(nodeAttId)) {
              ranges.push({ from: pos, to: pos + node.nodeSize });
            }
          }
        });
        if (ranges.length === 0) return;
        const tr = state.tr;
        for (let i = ranges.length - 1; i >= 0; i -= 1) {
          const range = ranges[i];
          if (range) tr.delete(range.from, range.to);
        }
        active.view.dispatch(tr);
        setIsEmpty(isComposerDocEmpty(active.state.doc));
      },
      focusFirstMissingImageRef: (liveAttachmentIds: ReadonlySet<string>) => {
        const active = editorRef.current;
        if (active.isDestroyed) return false;
        const found: number[] = [];
        active.state.doc.descendants((node, pos) => {
          if (found.length > 0) return false;
          if (
            node.type.name === COMPOSER_TOKEN_NODE_NAME &&
            node.attrs.kind === 'image_ref'
          ) {
            const nodeAttId =
              (typeof node.attrs.attachmentId === 'string' &&
                node.attrs.attachmentId) ||
              (typeof node.attrs.id === 'string' ? node.attrs.id : '');
            if (!liveAttachmentIds.has(nodeAttId)) {
              found.push(pos);
              return false;
            }
          }
          return true;
        });
        const targetPos = found[0];
        if (targetPos === undefined) return false;
        const domEl = active.view.dom.querySelector<HTMLElement>(
          '[data-token-kind="image_ref"][data-image-missing="true"]',
        );
        if (domEl && typeof domEl.scrollIntoView === 'function') {
          domEl.scrollIntoView({ block: 'nearest' });
        }
        const reattachBtn = domEl?.querySelector<HTMLButtonElement>('button');
        if (reattachBtn) {
          reattachBtn.focus();
        } else {
          active.commands.focus(targetPos);
        }
        return true;
      },
      replaceRangeWithToken: (
        from: number,
        to: number,
        attrs: ComposerTokenAttrs,
      ) => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        const safeFrom = Math.max(
          0,
          Math.min(from, active.state.doc.content.size),
        );
        const safeTo = Math.max(
          safeFrom,
          Math.min(to, active.state.doc.content.size),
        );
        const hasTrailingSpace = nextCharIsWhitespace(active.state.doc, safeTo);
        const nodes: JSONContent[] = hasTrailingSpace
          ? [{ type: COMPOSER_TOKEN_NODE_NAME, attrs }]
          : [
              { type: COMPOSER_TOKEN_NODE_NAME, attrs },
              { type: 'text', text: ' ' },
            ];
        active
          .chain()
          .focus()
          .insertContentAt({ from: safeFrom, to: safeTo }, nodes)
          .run();
        if (hasTrailingSpace) {
          const afterTokenAndSpace = Math.min(
            safeFrom + 2,
            active.state.doc.content.size,
          );
          active.commands.setTextSelection(afterTokenAndSpace);
        }
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onTriggerRef.current(null);
      },
      insertNewline: () => {
        const active = editorRef.current;
        if (active.isDestroyed) return;
        active.chain().focus().splitBlock().run();
        setIsEmpty(isComposerDocEmpty(active.state.doc));
      },
      getSerialized: () => {
        const active = editorRef.current;
        if (active.isDestroyed) {
          return {
            segments: [],
            plainText: '',
            mentionedBotIds: [],
            hasContent: false,
          };
        }
        return serializeComposerDoc(active.state.doc);
      },
    }),
    [],
  );

  const imageContextValue = useMemo(
    () => ({ attachments, onReattachImage }),
    [attachments, onReattachImage],
  );

  const showPlaceholder = isEmpty && !composing;

  return (
    <ComposerBotsProvider value={bots}>
      <ComposerImageProvider value={imageContextValue}>
        <div className="grid items-start">
          {showPlaceholder && (
            <div
              aria-hidden="true"
              data-testid="composer-placeholder"
              className="pointer-events-none col-start-1 row-start-1 py-1 text-base leading-[1.6] text-muted-foreground select-none"
            >
              {placeholder}
            </div>
          )}
          <EditorContent
            editor={editor}
            className="col-start-1 row-start-1 min-w-0"
          />
        </div>
      </ComposerImageProvider>
    </ComposerBotsProvider>
  );
});
