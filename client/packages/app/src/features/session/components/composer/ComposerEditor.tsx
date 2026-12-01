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

import { ComposerBotsProvider } from './composer-bots-context';
import { ComposerTokenView } from './ComposerTokenView';
import './composer.css';

import type { WorkbenchBot } from '@/lib/api';
import {
  COMPOSER_TOKEN_NODE_NAME,
  ComposerTokenNode,
  findComposerTriTrigger,
  plainTextToTiptapContent,
  segmentsToTiptapContent,
  serializeComposerDoc,
  type ComposerSegment,
  type ComposerTokenAttrs,
  type ComposerTriggerMatch,
  type SerializedComposerMessage,
} from '@/lib/composer';

/** 命令式暴露给 Composer 外层的编辑器控制句柄。 */
export interface ComposerEditorHandle {
  focus: () => void;
  clear: () => void;
  setPlainText: (text: string) => void;
  setSegments: (segments: readonly ComposerSegment[]) => void;
  insertToken: (attrs: ComposerTokenAttrs) => void;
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
  ariaLabel: string;
  placeholder: string;
  initialText?: string;
  initialSegments?: readonly ComposerSegment[];
  bots: readonly WorkbenchBot[];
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

function detectTriggerFromEditor(
  editor: ReturnType<typeof useEditor>,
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
  return findComposerTriTrigger(textBefore, $from.start());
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
    ariaLabel,
    placeholder,
    initialText = '',
    initialSegments,
    bots,
    onChange,
    onTriggerChange,
    onKeyDown,
    onFocusChange,
    onPasteFiles,
  },
  ref,
) {
  const onChangeRef = useRef(onChange);
  const onTriggerRef = useRef(onTriggerChange);
  const onKeyDownRef = useRef(onKeyDown);
  const onFocusRef = useRef(onFocusChange);
  const onPasteFilesRef = useRef(onPasteFiles);
  const composingRef = useRef(false);
  const [composing, setComposing] = useState(false);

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
    content: initialContent,
    immediatelyRender: true,
    editorProps: {
      attributes: {
        ...(isSplitPane ? {} : { id: 'composer' }),
        role: 'textbox',
        'aria-multiline': 'true',
        'aria-label': ariaLabel,
        'aria-placeholder': placeholder,
        'data-testid': 'composer-editor',
        class:
          'ello-composer-editor w-full py-1 text-base leading-[1.57] text-foreground',
      },
      handleScrollToSelection: () =>
        typeof Range === 'undefined' ||
        typeof Range.prototype.getClientRects !== 'function',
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
              onTriggerRef.current(detectTriggerFromEditor(editorRef.current));
            }
          });
          return false;
        },
        paste: (_view, event) => {
          const files = [...(event.clipboardData?.files ?? [])];
          if (files.length > 0) {
            event.preventDefault();
            onPasteFilesRef.current(files);
            return true;
          }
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
        onTriggerRef.current(detectTriggerFromEditor(active));
      }
    },
    onSelectionUpdate: ({ editor: active }) => {
      if (!composingRef.current && !active.view.composing) {
        onTriggerRef.current(detectTriggerFromEditor(active));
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

  // 语言或占位符文案切换时即时同步无障碍属性。
  useEffect(() => {
    if (editor.isDestroyed) return;
    editor.view.dom.setAttribute('aria-label', ariaLabel);
    editor.view.dom.setAttribute('aria-placeholder', placeholder);
  }, [editor, ariaLabel, placeholder]);

  useImperativeHandle(
    ref,
    () => ({
      focus: () => {
        if (!editorRef.current.isDestroyed) {
          editorRef.current.commands.focus('end');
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
        onTriggerRef.current(detectTriggerFromEditor(active));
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
        active
          .chain()
          .focus()
          .insertContent({ type: COMPOSER_TOKEN_NODE_NAME, attrs })
          .run();
        setIsEmpty(isComposerDocEmpty(active.state.doc));
        onTriggerRef.current(null);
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
        active
          .chain()
          .focus()
          .insertContentAt(
            { from: safeFrom, to: safeTo },
            { type: COMPOSER_TOKEN_NODE_NAME, attrs },
          )
          .run();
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

  const showPlaceholder = isEmpty && !composing;

  return (
    <ComposerBotsProvider value={bots}>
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
    </ComposerBotsProvider>
  );
});
