import { cjk } from '@streamdown/cjk';
import { code } from '@streamdown/code';
import { useQueryClient } from '@tanstack/react-query';
import { Check, ExternalLink, Layers } from 'lucide-react';
import {
  Component,
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';
import { Streamdown, type StreamdownTranslations } from 'streamdown';

import { isImeComposingEvent } from '../model/prompt-context-helpers';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useBotDetail,
  useBotSoul,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { describeError } from '@/lib/errors';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  useSoulMode,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const PLUGINS = { code, cjk };
const SHIKI_THEMES: ['github-light', 'github-dark'] = [
  'github-light',
  'github-dark',
];
const CONTROLS = {
  code: { copy: true, download: false },
  table: { copy: true, download: false, fullscreen: false },
  mermaid: false,
};
const TRANSLATIONS_ZH: Partial<StreamdownTranslations> = {
  copied: '已复制',
  copyCode: '复制代码',
  copyTable: '复制表格',
};

const TRANSLATIONS_EN: Partial<StreamdownTranslations> = {
  copied: 'Copied',
  copyCode: 'Copy code',
  copyTable: 'Copy table',
};

const SAFE_URL_PROTOCOLS = new Set(['http:', 'https:', 'mailto:']);

function sanitizeSoulUrl(url: string): string {
  const trimmed = url.trim();
  if (!trimmed || trimmed.startsWith('#') || trimmed.startsWith('/')) {
    return trimmed;
  }
  try {
    const parsed = new URL(trimmed);
    return SAFE_URL_PROTOCOLS.has(parsed.protocol) ? trimmed : '';
  } catch {
    return '';
  }
}

class SoulMarkdownBoundary extends Component<
  { text: string; children: ReactNode },
  { failed: boolean; prevText: string }
> {
  state = { failed: false, prevText: this.props.text };

  static getDerivedStateFromProps(
    props: { text: string },
    state: { failed: boolean; prevText: string },
  ) {
    if (props.text !== state.prevText) {
      return { failed: false, prevText: props.text };
    }
    return null;
  }

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (this.state.failed) {
      return (
        <pre className="font-mono text-xs whitespace-pre-wrap text-foreground">
          {this.props.text}
        </pre>
      );
    }
    return this.props.children;
  }
}

export interface SoulCardProps {
  botId: string;
  initialContent?: string;
  standalone?: boolean;
  popout?: boolean;
  onPopout?: () => void;
  /** 可选覆盖「预览完整提示词」点击行为（默认在右侧分屏打开/聚焦「提示词与上下文」Tab）。 */
  onPreviewPrompt?: () => void;
}

/** Bot 人格文档卡片：直连 `GET/PUT /v1/bots/{bot_id}/soul`，写时携带 `expected_etag` 防止覆盖冲突。 */
export function SoulCard({
  botId,
  initialContent,
  standalone = false,
  popout = false,
  onPopout,
  onPreviewPrompt,
}: SoulCardProps) {
  const { locale, t } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const soulQuery = useBotSoul(botId);
  const botDetailQuery = useBotDetail(botId);

  const soulMode = useSoulMode();
  const setSoulMode = useWorkbenchActions().setSoulMode;

  const remoteContent = soulQuery.data?.content ?? initialContent ?? '';
  const remoteEtag = soulQuery.data?.etag ?? '';

  const [draft, setDraft] = useState(remoteContent);
  const [savedText, setSavedText] = useState(remoteContent);
  const [saving, setSaving] = useState(false);

  const mountedRef = useRef(true);
  const savingRef = useRef(false);
  const prevBotIdRef = useRef(botId);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (prevBotIdRef.current !== botId) {
      prevBotIdRef.current = botId;
      setDraft(remoteContent);
      setSavedText(remoteContent);
      return;
    }
    if (remoteContent !== savedText) {
      setDraft((current) => (current === savedText ? remoteContent : current));
      setSavedText(remoteContent);
    }
  }, [botId, remoteContent, savedText]);

  const dirty = draft !== savedText;

  const saveSoul = useCallback(
    async (textToSave: string) => {
      if (savingRef.current || textToSave === savedText) return;
      if (!shell) {
        setSavedText(textToSave);
        return;
      }
      savingRef.current = true;
      setSaving(true);
      try {
        const updated = await shell.api.putBotSoul(botId, {
          content: textToSave,
          expected_etag: remoteEtag,
        });
        queryClient.setQueryData(queryKeys.botSoul(botId), updated);
        void Promise.all([
          queryClient.invalidateQueries({
            queryKey: queryKeys.botPromptPreview(botId),
          }),
          queryClient.invalidateQueries({
            predicate: (query) =>
              query.queryKey[0] === 'session' &&
              query.queryKey[2] === 'prompt-preview',
          }),
        ]);
        if (mountedRef.current) {
          setSavedText(updated.content);
          setDraft(updated.content);
          toast.success(t('bot.saved'));
        }
      } catch (err) {
        if (mountedRef.current) {
          toast.error(describeError(err).text);
        }
      } finally {
        savingRef.current = false;
        if (mountedRef.current) setSaving(false);
      }
    },
    [botId, queryClient, remoteEtag, savedText, shell, t],
  );

  const handleModeChange = (nextMode: 'read' | 'edit') => {
    if (nextMode === soulMode) return;
    if (nextMode === 'read' && dirty) {
      void saveSoul(draft);
    }
    setSoulMode(nextMode);
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (isImeComposingEvent(event)) {
      return;
    }
    if (
      (event.metaKey || event.ctrlKey) &&
      !event.altKey &&
      !event.shiftKey &&
      event.key.toLowerCase() === 's'
    ) {
      event.preventDefault();
      if (dirty) {
        void saveSoul(draft);
      }
    }
  };

  const handlePreviewPrompt = useCallback(() => {
    if (onPreviewPrompt) {
      onPreviewPrompt();
      return;
    }
    const wbState = getWorkbenchState();
    const layout = wbState.spacesByKey[botSpaceKey(botId)];
    const primaryActive = layout
      ? (layout.primary.tabs.find(
          (tab) => tab.id === layout.primary.activeTabId,
        ) ?? null)
      : null;
    const secondaryActive = layout?.secondary
      ? (layout.secondary.tabs.find(
          (tab) => tab.id === layout.secondary?.activeTabId,
        ) ?? null)
      : null;

    let activeSessionId: string | null = null;
    if (primaryActive?.kind === 'session' && primaryActive.sessionId) {
      activeSessionId = primaryActive.sessionId;
    } else if (primaryActive?.kind === 'home') {
      activeSessionId = botDetailQuery.data?.home_session_id ?? null;
    } else if (
      secondaryActive?.kind === 'session' &&
      secondaryActive.sessionId
    ) {
      activeSessionId = secondaryActive.sessionId;
    }

    getWorkbenchActions().openContextTab(botId, {
      sessionId: activeSessionId,
      title: t('ctx.tabTitle'),
    });
  }, [botDetailQuery.data?.home_session_id, botId, onPreviewPrompt, t]);

  const handleCancelEdit = () => {
    setDraft(savedText);
    setSoulMode('read');
  };

  const renderedMarkdown = dirty ? draft : savedText;

  return (
    <div
      data-testid="soul-card"
      className={cn(
        '@container grid grid-rows-[auto_minmax(0,1fr)] overflow-hidden rounded-lg border border-border bg-card',
        standalone && 'm-3 h-[calc(100%-24px)]',
      )}
    >
      <div
        data-testid="soul-card-header"
        className="flex min-h-11 flex-wrap items-center gap-x-1.5 gap-y-1 border-b border-border py-1.5 pr-2 pl-3"
      >
        <span className="shrink-0 font-mono text-xs font-medium text-foreground">
          SOUL.md
        </span>

        {dirty ? (
          <button
            type="button"
            disabled={saving}
            onClick={() => void saveSoul(draft)}
            className="inline-flex shrink-0 items-center gap-1 rounded-md bg-primary/12 px-1.5 py-0.5 text-[11px] font-medium whitespace-nowrap text-link transition-colors hover:bg-primary/20 disabled:opacity-50"
          >
            {t('bot.unsavedSave')}
          </button>
        ) : (
          <span className="inline-flex shrink-0 items-center gap-1 text-[11px] whitespace-nowrap text-muted-foreground">
            <Check aria-hidden className="size-3 text-success" />
            {t('bot.saved')}
          </span>
        )}

        <span className="min-w-0 flex-1" />

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              aria-label={t('ctx.previewFullPrompt')}
              data-testid="soul-preview-prompt-btn"
              onClick={handlePreviewPrompt}
              className="h-6 shrink-0 gap-1 px-1.5 text-[11px] text-muted-foreground hover:text-foreground"
            >
              <Layers aria-hidden className="size-3" />
              <span className="hidden @[380px]:inline">
                {t('ctx.previewFullPrompt')}
              </span>
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {t('ctx.previewFullPrompt')}
          </TooltipContent>
        </Tooltip>

        <div
          role="group"
          aria-label="SOUL.md"
          className="inline-flex shrink-0 items-center rounded-md border border-border bg-muted p-0.5"
        >
          <button
            type="button"
            aria-pressed={soulMode === 'read'}
            onClick={() => {
              handleModeChange('read');
            }}
            className={cn(
              'h-6 rounded-[5px] px-2 text-xs font-medium transition-colors',
              soulMode === 'read'
                ? 'bg-card text-foreground'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('bot.readMode')}
          </button>
          <button
            type="button"
            aria-pressed={soulMode === 'edit'}
            onClick={() => {
              handleModeChange('edit');
            }}
            className={cn(
              'h-6 rounded-[5px] px-2 text-xs font-medium transition-colors',
              soulMode === 'edit'
                ? 'bg-card text-foreground'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {t('bot.editMode')}
          </button>
        </div>

        {popout && onPopout ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('panel.openInTab')}
                onClick={onPopout}
              >
                <ExternalLink aria-hidden className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {t('panel.openInTab')}
            </TooltipContent>
          </Tooltip>
        ) : null}
      </div>

      <div className="min-h-[260px] overflow-y-auto overscroll-contain">
        {soulMode === 'edit' ? (
          <div className="flex h-full flex-col">
            <label className="sr-only" htmlFor={`soul-editor-${botId}`}>
              SOUL.md
            </label>
            <textarea
              id={`soul-editor-${botId}`}
              value={draft}
              onChange={(event) => {
                setDraft(event.target.value);
              }}
              onKeyDown={handleKeyDown}
              spellCheck={false}
              placeholder={t('bot.personaPh')}
              className="block min-h-[280px] w-full flex-1 resize-none border-0 bg-transparent px-5 py-4 font-mono text-xs leading-relaxed text-foreground shadow-none ring-0 outline-none focus:ring-0 focus:outline-none focus-visible:outline-none"
            />
            <div className="flex shrink-0 items-center justify-end gap-1.5 border-t border-border px-3 py-2">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                disabled={saving}
                onClick={handleCancelEdit}
              >
                {t('common.cancel')}
              </Button>
              <Button
                type="button"
                size="xs"
                loading={saving}
                disabled={!dirty}
                onClick={() => {
                  void saveSoul(draft);
                }}
              >
                {t('common.save')}
              </Button>
            </div>
          </div>
        ) : (
          <div className="mx-auto max-w-[70ch] px-5 py-4 text-sm leading-relaxed text-foreground [&_blockquote]:border-l-2 [&_blockquote]:border-border [&_blockquote]:pl-3 [&_blockquote]:text-muted-foreground [&_code]:rounded [&_code]:border [&_code]:border-border [&_code]:bg-muted [&_code]:px-1 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-xs [&_h1]:mb-2 [&_h1]:text-lg [&_h1]:font-bold [&_h1]:tracking-tight [&_h2]:mt-4 [&_h2]:mb-1.5 [&_h2]:text-sm [&_h2]:font-semibold [&_h3]:mt-3 [&_h3]:mb-1 [&_h3]:text-sm [&_h3]:font-medium [&_li]:my-1 [&_li]:text-foreground/90 [&_ol]:list-decimal [&_ol]:pl-5 [&_p]:my-2 [&_p]:text-foreground/90 [&_pre_code]:border-0 [&_pre_code]:bg-transparent [&_pre_code]:p-0 [&_ul]:list-disc [&_ul]:pl-5">
            {renderedMarkdown.trim() ? (
              <SoulMarkdownBoundary text={renderedMarkdown}>
                <Streamdown
                  mode="static"
                  isAnimating={false}
                  plugins={PLUGINS}
                  shikiTheme={SHIKI_THEMES}
                  controls={CONTROLS}
                  translations={
                    locale === 'en' ? TRANSLATIONS_EN : TRANSLATIONS_ZH
                  }
                  urlTransform={sanitizeSoulUrl}
                >
                  {renderedMarkdown}
                </Streamdown>
              </SoulMarkdownBoundary>
            ) : (
              <div className="text-xs text-muted-foreground">
                {t('bot.personaPh')}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
