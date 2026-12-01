import {
  ChevronDown,
  Monitor,
  MousePointerClick,
  PenTool,
  RotateCw,
  Send,
  Smartphone,
  X,
} from 'lucide-react';
import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
} from 'react';
import { toast } from 'sonner';

import { normalizeBrowserUrl } from '../model/panel-helpers';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

interface BrowserPin {
  id: string;
  tag: string;
  x: number;
  y: number;
  note: string;
}

export interface BrowserTabProps {
  sessionId: string | null;
  url: string;
  onUrlChange: (url: string) => void;
}

export function BrowserTab({ sessionId, url, onUrlChange }: BrowserTabProps) {
  const { t } = useI18n();
  const shell = useShell();

  const [urlInput, setUrlInput] = useState(url);
  const [device, setDevice] = useState<'desktop' | 'mobile'>('desktop');
  const [designMode, setDesignMode] = useState(false);
  const [loading, setLoading] = useState(false);
  const [pins, setPins] = useState<BrowserPin[]>([]);
  const [trayOpen, setTrayOpen] = useState(false);
  const [sending, setSending] = useState(false);

  const viewportRef = useRef<HTMLDivElement>(null);
  const pinSeqRef = useRef(0);
  const reloadTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (reloadTimerRef.current !== null) {
        clearTimeout(reloadTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    setUrlInput(url);
  }, [url]);

  const triggerReload = () => {
    if (reloadTimerRef.current !== null) {
      clearTimeout(reloadTimerRef.current);
    }
    setLoading(true);
    reloadTimerRef.current = setTimeout(() => {
      if (mountedRef.current) setLoading(false);
      reloadTimerRef.current = null;
    }, 180);
  };

  const commitUrl = () => {
    const normalized = normalizeBrowserUrl(urlInput);
    setUrlInput(normalized);
    onUrlChange(normalized);
    triggerReload();
  };

  const handleUrlKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      commitUrl();
    }
  };

  const handleViewportClick = (event: MouseEvent<HTMLDivElement>) => {
    if (!designMode) return;
    const viewport = viewportRef.current;
    if (!viewport) return;
    const target = event.target as HTMLElement | null;
    const picked = target?.closest<HTMLElement>('[data-pick]');
    if (!picked) return;

    const tag = picked.dataset.pick ?? 'element';
    const rect = viewport.getBoundingClientRect();
    const x =
      rect.width > 0
        ? Math.max(
            4,
            Math.min(96, ((event.clientX - rect.left) / rect.width) * 100),
          )
        : 50;
    const y =
      rect.height > 0
        ? Math.max(
            4,
            Math.min(96, ((event.clientY - rect.top) / rect.height) * 100),
          )
        : 50;

    pinSeqRef.current += 1;
    setPins((prev) => [
      ...prev,
      { id: `pin-${pinSeqRef.current}`, tag, x, y, note: '' },
    ]);
    setTrayOpen(true);
  };

  const handleUpdateNote = (id: string, note: string) => {
    setPins((prev) =>
      prev.map((pin) => (pin.id === id ? { ...pin, note } : pin)),
    );
  };

  const handleRemovePin = (id: string) => {
    setPins((prev) => prev.filter((pin) => pin.id !== id));
  };

  const handleSendAnnotations = async () => {
    if (pins.length === 0 || sending) return;
    const lines = pins.map((pin, idx) => {
      const note = pin.note.trim();
      return note
        ? `${idx + 1}. [${pin.tag}] ${note}`
        : `${idx + 1}. [${pin.tag}]`;
    });
    const message = `[Browser ${url}]\n${lines.join('\n')}`;

    setSending(true);
    try {
      if (shell && sessionId) {
        await shell.send(sessionId, message);
      }
      if (mountedRef.current) {
        setPins([]);
        setDesignMode(false);
        toast.success(t('diff.sentToChat'));
      }
    } catch (err) {
      if (mountedRef.current) {
        toast.error(err instanceof Error ? err.message : String(err));
      }
    } finally {
      if (mountedRef.current) setSending(false);
    }
  };

  return (
    <div className="grid h-full min-w-0 grid-rows-[44px_minmax(0,1fr)_auto] overflow-hidden">
      {/* Toolbar */}
      <div className="flex min-w-0 items-center gap-1.5 overflow-hidden border-b border-border px-2">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t('code.refresh')}
              onClick={triggerReload}
            >
              <RotateCw
                aria-hidden
                className={cn('size-3.5', loading && 'animate-spin')}
              />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{t('code.refresh')}</TooltipContent>
        </Tooltip>

        <label className="flex h-7 min-w-0 flex-1 items-center gap-1.5 rounded-md border border-border bg-muted px-2 font-mono text-xs text-muted-foreground">
          <span
            aria-hidden
            className="size-1.5 shrink-0 rounded-full bg-success"
          />
          <span className="sr-only">URL</span>
          <input
            type="text"
            value={urlInput}
            onChange={(event) => {
              setUrlInput(event.target.value);
            }}
            onBlur={commitUrl}
            onKeyDown={handleUrlKeyDown}
            spellCheck={false}
            autoComplete="off"
            className="min-w-0 flex-1 border-0 bg-transparent font-mono text-xs text-foreground focus:outline-none"
          />
        </label>

        {/* Icon-only Desktop / Mobile viewport toggle */}
        <div
          role="group"
          aria-label="Viewport"
          className="inline-flex shrink-0 items-center rounded-md border border-border bg-muted p-0.5"
        >
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-pressed={device === 'desktop'}
                aria-label={t('browser.desktop')}
                onClick={() => {
                  setDevice('desktop');
                }}
                className={cn(
                  'inline-grid h-6 w-7 place-items-center rounded-[4px] transition-colors',
                  device === 'desktop'
                    ? 'bg-card text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <Monitor aria-hidden className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              {t('browser.desktop')}
            </TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-pressed={device === 'mobile'}
                aria-label={t('browser.mobile')}
                onClick={() => {
                  setDevice('mobile');
                }}
                className={cn(
                  'inline-grid h-6 w-7 place-items-center rounded-[4px] transition-colors',
                  device === 'mobile'
                    ? 'bg-card text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <Smartphone aria-hidden className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom">{t('browser.mobile')}</TooltipContent>
          </Tooltip>
        </div>

        {/* Design mode toggle */}
        <button
          type="button"
          aria-pressed={designMode}
          onClick={() => {
            setDesignMode((prev) => !prev);
          }}
          className={cn(
            'inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-xs font-medium whitespace-nowrap transition-colors',
            designMode
              ? 'bg-primary/15 text-link'
              : 'text-muted-foreground hover:bg-accent hover:text-foreground',
          )}
        >
          <MousePointerClick aria-hidden className="size-3.5" />
          <span>{t('browser.designMode')}</span>
        </button>
      </div>

      {/* Preview stage */}
      <div className="grid min-w-0 content-start justify-items-center overflow-x-hidden overflow-y-auto bg-background p-3">
        <div
          ref={viewportRef}
          onClick={handleViewportClick}
          className={cn(
            'relative max-w-full min-w-0 overflow-hidden border border-border bg-card text-card-foreground shadow-sm transition-[width,opacity] duration-200',
            device === 'mobile'
              ? 'w-[260px] rounded-[22px]'
              : 'w-full rounded-lg',
            designMode &&
              'cursor-crosshair [&_[data-pick]:hover]:outline [&_[data-pick]:hover]:outline-2 [&_[data-pick]:hover]:outline-offset-2 [&_[data-pick]:hover]:outline-primary [&_[data-pick]:hover]:outline-dashed',
            loading && 'opacity-40',
          )}
        >
          <div
            data-pick="nav"
            className="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2.5 text-2xs"
          >
            <strong className="text-xs font-bold text-foreground">
              Ello Web
            </strong>
            <span className="flex-1" />
            <span className="text-muted-foreground">Docs</span>
            <span className="text-muted-foreground">Pricing</span>
            <span className="text-muted-foreground">Login</span>
          </div>

          <div className="px-3 pt-5 pb-3.5">
            <h4
              data-pick="h1"
              className="mb-1.5 text-base leading-snug font-bold tracking-tight text-foreground"
            >
              Your Bots, one workbench
            </h4>
            <p
              data-pick="lead"
              className="mb-3 text-2xs leading-relaxed text-muted-foreground"
            >
              Dispatch tasks, approve commands and review changes from a single
              desktop window.
            </p>
            <span
              data-pick="cta"
              className="inline-block rounded-md bg-primary px-3 py-1.5 text-2xs font-semibold text-primary-foreground"
            >
              Download for macOS
            </span>
          </div>

          <div
            className={cn(
              'grid gap-2 px-3 pt-1 pb-3.5',
              device === 'mobile' ? 'grid-cols-1' : 'grid-cols-3',
            )}
          >
            <div
              data-pick="card-1"
              className="min-w-0 overflow-hidden rounded-lg border border-border p-2 text-2xs text-muted-foreground"
            >
              <div className="mb-1.5 size-4.5 rounded-[5px] bg-primary" />
              <strong className="block text-xs text-foreground">Primary</strong>
              <span className="font-mono">--primary</span>
            </div>
            <div
              data-pick="card-2"
              className="min-w-0 overflow-hidden rounded-lg border border-border p-2 text-2xs text-muted-foreground"
            >
              <div className="mb-1.5 size-4.5 rounded-[5px] bg-foreground" />
              <strong className="block text-xs text-foreground">Ink</strong>
              <span className="font-mono">--foreground</span>
            </div>
            <div
              data-pick="card-3"
              className="min-w-0 overflow-hidden rounded-lg border border-border p-2 text-2xs text-muted-foreground"
            >
              <div className="mb-1.5 size-4.5 rounded-[5px] border border-border bg-muted" />
              <strong className="block text-xs text-foreground">Muted</strong>
              <span className="font-mono">--muted</span>
            </div>
          </div>

          {pins.map((pin, index) => (
            <span
              key={pin.id}
              aria-hidden
              style={{ left: `${pin.x}%`, top: `${pin.y}%` }}
              className="pointer-events-none absolute z-10 -mt-2.5 -ml-2.5 grid size-5 place-items-center rounded-full bg-primary text-2xs font-bold text-primary-foreground ring-2 ring-card"
            >
              {index + 1}
            </span>
          ))}
        </div>
      </div>

      {/* Collapsible Annotations Tray */}
      <div className="min-w-0 overflow-hidden border-t border-border bg-sidebar">
        <button
          type="button"
          aria-expanded={trayOpen}
          onClick={() => {
            setTrayOpen((prev) => !prev);
          }}
          className="flex h-10 w-full items-center gap-2 px-3 text-xs font-semibold text-muted-foreground transition-colors hover:text-foreground"
        >
          <ChevronDown
            aria-hidden
            className={cn(
              'size-3.5 transition-transform',
              !trayOpen && '-rotate-90',
            )}
          />
          <PenTool aria-hidden className="size-3.5" />
          <span>{t('browser.annotations')}</span>
          <span className="inline-grid h-4.5 min-w-5 place-items-center rounded-full bg-muted px-1.5 font-mono text-2xs text-muted-foreground tabular-nums">
            {pins.length}
          </span>
          <span className="flex-1" />
        </button>

        {trayOpen ? (
          pins.length > 0 ? (
            <div>
              <div className="grid max-h-48 min-w-0 gap-1.5 overflow-y-auto px-3 pb-2.5">
                {pins.map((pin, index) => (
                  <div
                    key={pin.id}
                    className="flex min-w-0 items-center gap-1.5"
                  >
                    <span className="grid size-4.5 shrink-0 place-items-center rounded-full bg-primary text-2xs font-bold text-primary-foreground">
                      {index + 1}
                    </span>
                    <span className="max-w-18 shrink-0 truncate font-mono text-2xs text-muted-foreground">
                      {pin.tag}
                    </span>
                    <label
                      className="sr-only"
                      htmlFor={`browser-ann-${pin.id}`}
                    >
                      {t('browser.annPh')}
                    </label>
                    <input
                      id={`browser-ann-${pin.id}`}
                      type="text"
                      value={pin.note}
                      onChange={(event) => {
                        handleUpdateNote(pin.id, event.target.value);
                      }}
                      placeholder={t('browser.annPh')}
                      className="h-7 min-w-0 flex-1 rounded-md border border-border bg-card px-2 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={`${t('composer.removeChip')} ${index + 1}`}
                      onClick={() => {
                        handleRemovePin(pin.id);
                      }}
                    >
                      <X aria-hidden className="size-3" />
                    </Button>
                  </div>
                ))}
              </div>

              <div className="flex flex-wrap justify-end gap-1.5 px-3 pb-3">
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={() => {
                    setPins([]);
                  }}
                >
                  {t('common.clearAll')}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  disabled={sending}
                  onClick={() => {
                    void handleSendAnnotations();
                  }}
                >
                  <Send aria-hidden className="size-3" />
                  {t('diff.sendToChat')}
                </Button>
              </div>
            </div>
          ) : (
            <p className="px-3 pb-3 text-xs text-muted-foreground">
              {t('browser.noAnn')}
            </p>
          )
        ) : null}
      </div>
    </div>
  );
}
