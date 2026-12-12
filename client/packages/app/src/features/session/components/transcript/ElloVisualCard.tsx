import { ArrowUpRight, Download, ShieldAlert } from 'lucide-react';
import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';

import {
  buildElloVisualDocument,
  ELLO_VISUAL_MAX_BYTES,
  ELLO_VISUAL_PING_INTERVAL_MS,
  extractElloThemeVars,
  generateRandomHex,
  getCachedVisualHeight,
  setCachedVisualHeight,
  validateElloVisualFilename,
  VisualHeightGovernor,
} from './ello-visual-security';

import { Button } from '@/components/ui/button';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface ElloVisualCardProps {
  file: string;
  title?: string;
  sessionId?: string | null;
  /** 测试 / Storybook 注入 HTML，跳过网络请求。 */
  htmlOverride?: string;
  /** 测试 / Storybook 注入是否包含本地图片（用于验证双模式互斥 CSP）。 */
  hasLocalImagesOverride?: boolean;
  /** 测试 / Storybook 注入修订哈希。 */
  revisionOverride?: string;
  /** 点击「在右分屏打开 ↗」的可选回调覆写。 */
  onOpenInRightSplit?: (payload: {
    file: string;
    title: string;
    html: string;
  }) => void;
}

/**
 * 聊天气泡内嵌动态 HTML 视觉卡（`::ello-visual`）：
 * - `<iframe sandbox="allow-scripts" referrerPolicy="no-referrer" name="ello-visual:<channel>">`（绝不给 `allow-same-origin`）
 * - 严格双模式互斥 CSP + 25+ 语义主题变量首帧注入 + `html.dark` 0ms `postMessage` 热同步
 * - `80px ~ 4000px` 高度治理与等步长死循环熔断 + 5s `ping/pong` 异常重载熔断
 * - 悬停右上角轻工具栏提供「在右分屏打开 ↗」与「导出 HTML」
 */
export const ElloVisualCard = memo(function ElloVisualCard({
  file,
  title,
  sessionId,
  htmlOverride,
  hasLocalImagesOverride,
  revisionOverride,
  onOpenInRightSplit,
}: ElloVisualCardProps) {
  const { pick } = useI18n();
  const shell = useShell();

  const validFile = validateElloVisualFilename(file);
  const displayTitle = title?.trim() || file;

  const [fetchedHtml, setFetchedHtml] = useState<string | null>(null);
  const [fetchedHasLocalImages, setFetchedHasLocalImages] = useState(false);
  const [fetchedRevision, setFetchedRevision] = useState<string | undefined>(
    undefined,
  );
  const [loadError, setLoadError] = useState<string | null>(null);
  const [tripwireTripped, setTripwireTripped] = useState(false);

  const channel = useMemo(() => generateRandomHex(8), []);
  const bootstrapNonce = useMemo(() => generateRandomHex(16), []);
  const iframeRef = useRef<HTMLIFrameElement>(null);

  const effectiveRevision = revisionOverride ?? fetchedRevision;
  const governorRef = useRef<VisualHeightGovernor>(
    new VisualHeightGovernor(getCachedVisualHeight(effectiveRevision) ?? 120),
  );
  const [height, setHeight] = useState<number>(
    () => governorRef.current.currentHeight,
  );

  // 拉取会话隔离目录下的视觉 HTML
  useEffect(() => {
    if (!validFile || htmlOverride !== undefined) return;
    if (!sessionId || !shell) return;
    const controller = new AbortController();
    setLoadError(null);
    void shell.api
      .getSessionVisual(sessionId, file, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return;
        if (new Blob([res.html]).size > ELLO_VISUAL_MAX_BYTES) {
          setLoadError(
            pick({
              zh: '视觉卡文件超过 512 KB 安全上限',
              en: 'Visual card exceeds 512 KB safety limit',
            }),
          );
          return;
        }
        setFetchedHtml(res.html);
        setFetchedHasLocalImages(Boolean(res.has_local_images));
        setFetchedRevision(res.revision);
        const cached = getCachedVisualHeight(res.revision);
        if (cached !== null) {
          governorRef.current = new VisualHeightGovernor(cached);
          setHeight(cached);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setLoadError(
            pick({
              zh: '视觉卡内容暂不可用',
              en: 'Visual card content unavailable',
            }),
          );
        }
      });
    return () => {
      controller.abort();
    };
  }, [file, htmlOverride, pick, sessionId, shell, validFile]);

  const rawHtml = htmlOverride ?? fetchedHtml ?? '';
  const hasLocalImages = hasLocalImagesOverride ?? fetchedHasLocalImages;

  const srcDoc = useMemo(() => {
    if (!validFile || !rawHtml) return '';
    const { dark, vars } = extractElloThemeVars();
    return buildElloVisualDocument({
      html: rawHtml,
      channel,
      hasLocalImages,
      dark,
      themeVars: vars,
      bootstrapNonce,
    });
  }, [bootstrapNonce, channel, hasLocalImages, rawHtml, validFile]);

  const postTheme = useCallback(() => {
    const target = iframeRef.current?.contentWindow;
    if (!target) return;
    const { dark, vars } = extractElloThemeVars();
    target.postMessage({ type: 'ello-visual:theme', channel, dark, vars }, '*');
  }, [channel]);

  // 监听 html.dark 变化并在挂载后立即同步一次主题变量，避免早于 ThemeRoot/ThemeEffect 渲染导致暗黑首帧白底
  useEffect(() => {
    if (typeof document === 'undefined' || !srcDoc) return;
    const observer = new MutationObserver(postTheme);
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class', 'data-theme'],
    });
    postTheme();
    return () => {
      observer.disconnect();
    };
  }, [postTheme, srcDoc]);

  // 监听 iframe 高度上报、就绪握手与 ping/pong 5 秒心跳熔断
  useEffect(() => {
    if (!srcDoc || tripwireTripped) return;
    let pingSeq = 0;
    let missedPongs = 0;

    const handleMessage = (event: MessageEvent) => {
      const iframeWindow = iframeRef.current?.contentWindow;
      if (!iframeWindow || event.source !== iframeWindow) return;
      const data = event.data as
        | { type?: string; channel?: string; height?: number; seq?: number }
        | null
        | undefined;
      if (!data || data.channel !== channel) return;
      if (data.type === 'ello-visual:ready') {
        postTheme();
      } else if (
        data.type === 'ello-visual:height' &&
        typeof data.height === 'number'
      ) {
        const next = governorRef.current.update(data.height);
        setHeight(next.height);
        setCachedVisualHeight(effectiveRevision, next.height);
      } else if (data.type === 'ello-visual:pong') {
        missedPongs = 0;
      }
    };

    window.addEventListener('message', handleMessage);

    const timer = window.setInterval(() => {
      const target = iframeRef.current?.contentWindow;
      if (!target) return;
      if (missedPongs >= 3) {
        setTripwireTripped(true);
        return;
      }
      pingSeq += 1;
      missedPongs += 1;
      target.postMessage(
        { type: 'ello-visual:ping', channel, seq: pingSeq },
        '*',
      );
    }, ELLO_VISUAL_PING_INTERVAL_MS);

    return () => {
      window.removeEventListener('message', handleMessage);
      window.clearInterval(timer);
    };
  }, [channel, effectiveRevision, postTheme, srcDoc, tripwireTripped]);

  const handleOpenRightSplit = useCallback(() => {
    if (!rawHtml) return;
    if (onOpenInRightSplit) {
      onOpenInRightSplit({ file, title: displayTitle, html: rawHtml });
      return;
    }
    const wbState = getWorkbenchState();
    const targetBotId =
      extractBotIdFromSpaceKey(wbState.activeSpaceKey) ??
      extractBotIdFromSpaceKey(wbState.lastBotSpaceKey);
    if (!targetBotId) return;
    getWorkbenchActions().openToolTab(
      targetBotId,
      {
        kind: 'preview',
        id: `preview:visual:${file}`,
        title: displayTitle,
        filePath: file,
        previewHtml: rawHtml,
      },
      'secondary',
    );
  }, [displayTitle, file, onOpenInRightSplit, rawHtml]);

  const handleExportHtml = useCallback(() => {
    if (!rawHtml) return;
    const blob = new Blob([rawHtml], { type: 'text/html;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = file;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
  }, [file, rawHtml]);

  if (!validFile) {
    return null;
  }

  return (
    <figure
      data-testid="ello-visual-card"
      data-visual-file={file}
      data-visual-csp-mode={hasLocalImages ? 'local-images' : 'cdn-sandbox'}
      className="group relative my-3 overflow-hidden rounded-lg border border-border bg-card"
    >
      {/* 悬停右上角轻工具栏（标注允许原生浏览器，不触发遮挡） */}
      {rawHtml && !tripwireTripped && (
        <div
          data-ello-allow-native-browser="true"
          className={cn(
            'absolute top-2 right-2 z-10 flex items-center gap-1 rounded-md border border-border bg-popover/95 p-0.5 shadow-sm backdrop-blur-xs transition-opacity duration-[120ms]',
            'opacity-0 group-focus-within:opacity-100 group-hover:opacity-100',
          )}
        >
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-testid="ello-visual-open-split"
            onClick={handleOpenRightSplit}
          >
            <span>
              {pick({ zh: '在右分屏打开', en: 'Open in right split' })}
            </span>
            <ArrowUpRight aria-hidden className="ml-0.5 size-3" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            data-testid="ello-visual-export"
            aria-label={pick({ zh: '导出 HTML', en: 'Export HTML' })}
            onClick={handleExportHtml}
          >
            <Download className="size-3.5" />
          </Button>
        </div>
      )}

      {tripwireTripped ? (
        <div className="flex items-center gap-2 px-3 py-4 text-xs text-muted-foreground">
          <ShieldAlert aria-hidden className="size-4 shrink-0 text-warning" />
          <span>
            {pick({
              zh: '检测到沙箱卡片异常重载，已自动熔断保护。',
              en: 'Sandbox visual card tripped safety guard and was unloaded.',
            })}
          </span>
        </div>
      ) : loadError ? (
        <div className="px-3 py-3 text-xs text-muted-foreground">
          {loadError}
        </div>
      ) : !srcDoc ? (
        <div className="flex h-[120px] items-center justify-center text-xs text-muted-foreground">
          {pick({ zh: '正在加载视觉卡片…', en: 'Loading visual card…' })}
        </div>
      ) : (
        <iframe
          ref={iframeRef}
          title={displayTitle}
          name={`ello-visual:${channel}`}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          srcDoc={srcDoc}
          onLoad={postTheme}
          style={{ height: `${height}px` }}
          className="block w-full border-0 bg-transparent"
        />
      )}

      <figcaption className="flex min-w-0 items-center justify-between gap-2 border-t border-border/70 px-3 py-1.5 text-2xs text-muted-foreground">
        <span className="min-w-0 flex-1 truncate font-medium text-foreground">
          {displayTitle}
        </span>
        <span title={file} className="max-w-[40%] shrink-0 truncate font-mono">
          {file}
        </span>
      </figcaption>
    </figure>
  );
});
