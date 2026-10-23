import {
  contentText,
  EFFORT_LEVELS,
  effortLevel,
  modelAcceptsImages,
  parseEffort,
  parseSlash,
  type CommandSpec,
  type EffortLevel,
  type ParamOption,
  type SessionState,
} from '@ello/client';
import { ArrowUp, Loader2, Square } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';

import { useCompletion } from '../../api/use-completion';
import { loadModels, resolveModel, useModels } from '../../api/use-models';
import {
  commandProvider,
  fileProvider,
  optionProvider,
  skillProvider,
  type Suggestion,
} from '../../model/completion';
import { optionId } from '../../model/completion-ids';
import { checkImage, IMAGE_TYPES, readImage } from '../../model/images';

import { AddImageButton, Attachments } from './Attachments';
import { CompletionList } from './CompletionList';
import { EffortPill, ModelPill } from './ComposerPills';
import { CwdPicker } from './CwdPicker';
import { QueueStrip } from './QueueStrip';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  refreshSessions,
  registry,
  text as labelText,
  type AppCommandHost,
} from '@/features/commands';
import { describeError, type ErrorView } from '@/lib/errors';
import { primaryModifier } from '@/lib/keymap';
import { isMac } from '@/lib/platform';
import { useConnectionView } from '@/store/connections';
import { getPrefsState } from '@/store/prefs';
import {
  draftKey,
  EMPTY_DRAFT,
  getUiState,
  useUiStore,
  type Attachment,
  type Draft,
} from '@/store/ui';
import { cn } from '@/utils/cn';

const ESC_GUARD_MS = 300;

interface Props {
  connectionId: string;
  host: AppCommandHost;
  /** 已打开的会话；草稿为 null。 */
  session: SessionState | null;
  /** 草稿：新会话的执行目录（远端与 Web 版为 null，由 Server 使用 workspace）。 */
  draftCwd?: string | null;
  /** 草稿中显示执行目录选择器（本机）。 */
  localDraft?: boolean;
  canPickFolder?: boolean;
  onPickFolder?(): void;
  recentCwds?: readonly string[];
  onDraftCwd?(cwd: string): void;
}

/** 本会话已发送的文本（输入历史，旧的在前）；`!` 命令也进入历史。 */
function sentHistory(session: SessionState | null): string[] {
  if (!session) return [];
  const out: string[] = [];
  for (const entry of session.entries) {
    if (entry.kind === 'input' && entry.source === 'user') {
      const text = contentText(entry.content);
      if (text.trim()) out.push(text);
    } else if (entry.kind === 'shell') out.push(`!${entry.command}`);
  }
  return out;
}

export function Composer({
  connectionId,
  host,
  session,
  draftCwd = null,
  localDraft = false,
  canPickFolder = false,
  onPickFolder,
  recentCwds = [],
  onDraftCwd,
}: Props) {
  const client = host.client;
  const sessionId = session?.sessionId ?? null;
  const key = draftKey(connectionId, sessionId);
  const draft = useUiStore((state) => state.drafts[key] ?? EMPTY_DRAFT);
  const setDraftStore = useUiStore((state) => state.setDraft);
  const draftParams = useUiStore((state) => state.draftParams[connectionId]);
  const connection = useConnectionView(
    connectionId,
    (state) => state?.connection.status,
  );
  const connected = connection === 'connected';
  const cwd = session?.cwd ?? draftCwd;
  const models = useModels(client, cwd, connected);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const listId = useId();
  const [cursor, setCursor] = useState(0);
  const [error, setError] = useState<ErrorView | null>(null);
  const [imageError, setImageError] = useState<string | null>(null);
  const [sending, setSending] = useState(false);
  const [interrupting, setInterrupting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [focused, setFocused] = useState(false);
  const history = useRef<{ index: number; saved: string } | null>(null);
  const pendingSelection = useRef<[number, number] | null>(null);

  const running = session ? session.status.state !== 'idle' : false;
  const shell = draft.text.startsWith('!');
  const modelRef = session?.params.model ?? draftParams?.model ?? null;
  const modelName = resolveModel(models, modelRef);
  const effort: EffortLevel = session
    ? effortLevel(session.params.model_settings)
    : ((draftParams?.effort as EffortLevel | null) ?? 'default');
  const imagesOk = models
    ? modelAcceptsImages(models, modelRef ?? 'primary')
    : true;

  const setDraft = useCallback(
    (next: Draft) => setDraftStore(key, next),
    [key, setDraftStore],
  );
  const setText = useCallback(
    (value: string, selection?: [number, number]) => {
      const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
      setDraftStore(key, { ...current, text: value });
      pendingSelection.current = selection ?? [value.length, value.length];
      setCursor(selection?.[1] ?? value.length);
    },
    [key, setDraftStore],
  );

  // 恢复选择区（补全接受、/rename 预填后选中标题）。
  useEffect(() => {
    const node = textarea.current;
    const selection = pendingSelection.current;
    if (!node || !selection) return;
    pendingSelection.current = null;
    node.setSelectionRange(selection[0], selection[1]);
  });

  // 外部请求聚焦（新建、切换会话、回退填回）。
  useEffect(() => {
    const focus = () => textarea.current?.focus();
    window.addEventListener('ello:focus-composer', focus);
    focus();
    return () => window.removeEventListener('ello:focus-composer', focus);
  }, [key]);

  // 输入框高度：1 行到视口 40%。
  useEffect(() => {
    const node = textarea.current;
    if (!node) return;
    node.style.height = 'auto';
    node.style.height = `${Math.min(node.scrollHeight, window.innerHeight * 0.4)}px`;
  }, [draft.text]);

  // 草稿中的 /model 与 /effort 只改草稿参数；其余命令按共享注册表的可用条件。
  const override = useCallback(
    (
      spec: CommandSpec<never>,
    ): {
      enabled: true | string;
      options?(signal: AbortSignal): Promise<readonly ParamOption[]>;
    } | null => {
      if (sessionId !== null) return null;
      if (spec.id === 'session.model') {
        return {
          enabled: connected ? true : '未连接',
          options: async () => {
            const list = await loadModels(client, cwd);
            const current = resolveModel(
              list,
              getUiState().draftParams[connectionId]?.model ?? null,
            );
            return list.models.map((model) => ({
              value: model.name,
              title: model.name,
              current: model.name === current,
            }));
          },
        };
      }
      if (spec.id === 'session.effort') {
        return {
          enabled: true,
          options: async () => {
            const level =
              getUiState().draftParams[connectionId]?.effort ?? 'default';
            return EFFORT_LEVELS.map((value) => ({
              value,
              title: { key: `effort.${value}` },
              current: value === level,
            }));
          },
        };
      }
      return null;
    },
    [client, connected, connectionId, cwd, sessionId],
  );

  const options = useMemo(
    () =>
      optionProvider({
        registry: registry as never,
        host: () => host as never,
        override,
      }),
    [host, override],
  );
  const skills = useMemo(
    () =>
      skillProvider((signal) =>
        client.request('skill.list', cwd ? { cwd } : {}, { signal }),
      ),
    [client, cwd],
  );
  const providers = useMemo(
    () => [
      options,
      commandProvider({
        registry: registry as never,
        host: () => host as never,
        override,
      }),
      fileProvider((query, signal) =>
        client.request(
          'fs.search',
          { ...(cwd ? { cwd } : {}), query },
          { signal },
        ),
      ),
      skills,
    ],
    [client, cwd, host, options, override, skills],
  );
  useEffect(() => {
    const invalidate = () => skills.invalidate();
    window.addEventListener('focus', invalidate);
    return () => window.removeEventListener('focus', invalidate);
  }, [skills]);

  const completion = useCompletion(shell ? [] : providers, draft.text, cursor);

  const runDraftCommand = async (
    spec: CommandSpec<never>,
    arg: string | undefined,
  ): Promise<boolean> => {
    if (spec.id === 'session.model') {
      if (!arg) return false;
      getUiState().setDraftParams(connectionId, { model: arg });
      return true;
    }
    if (spec.id === 'session.effort') {
      if (!arg || parseEffort(arg) === null) return false;
      getUiState().setDraftParams(connectionId, {
        effort: arg.toLowerCase() === 'default' ? null : arg.toLowerCase(),
      });
      return true;
    }
    return false;
  };

  /** 执行一条 `/` 命令；需要选择参数而没有给出时打开选项浮层。失败时命令文本放回输入框。 */
  const executeCommand = async (
    spec: CommandSpec<never>,
    rawArgs: string,
    menu = false,
  ): Promise<void> => {
    const commandText = `/${spec.slash}${rawArgs ? ` ${rawArgs}` : ''}`;
    const enabled =
      override(spec)?.enabled ??
      (() => {
        const value =
          (spec as unknown as CommandSpec<AppCommandHost>).enabled?.(host) ??
          true;
        return value === true ? true : labelText(value);
      })();
    if (enabled !== true) {
      setError({ text: enabled, code: null, detail: null });
      return;
    }
    const param = (spec as unknown as CommandSpec<AppCommandHost>).param;
    if (param?.kind === 'choice' && !rawArgs) {
      setText(`/${spec.slash} `);
      return;
    }
    if (param?.kind === 'choice' && rawArgs) {
      // 值不匹配任何选项时显示选项让用户选。
      const list = await (override(spec)?.options?.(
        new AbortController().signal,
      ) ?? Promise.resolve(param.options(host, new AbortController().signal)));
      if (
        !list.some(
          (option) => option.value.toLowerCase() === rawArgs.toLowerCase(),
        )
      ) {
        setText(`/${spec.slash} ${rawArgs}`);
        return;
      }
    }
    if (
      param?.kind === 'text' &&
      param.validate &&
      (rawArgs || !param.optional)
    ) {
      const valid = param.validate(rawArgs);
      if (valid !== true) {
        setError({ text: labelText(valid), code: null, detail: null });
        return;
      }
    }
    // 药丸与菜单入口不动输入框里的文字。
    if (!menu) setText('');
    setError(null);
    try {
      if (
        sessionId === null &&
        (await runDraftCommand(spec, rawArgs || undefined))
      )
        return;
      await (spec as unknown as CommandSpec<AppCommandHost>).run(
        host,
        rawArgs || undefined,
      );
      if (
        [
          'session.fork',
          'session.rewind',
          'session.rename',
          'session.delete',
        ].includes(spec.id)
      )
        refreshSessions(client);
    } catch (failure) {
      if (!menu) setText(commandText);
      setError(describeError(failure));
    }
  };

  /** 草稿首次发送：创建会话（执行目录、模型），应用思考强度，再路由到新会话。 */
  const ensureSession = async (): Promise<string> => {
    if (sessionId) return sessionId;
    const params = getUiState().draftParams[connectionId];
    const snapshot = await client.createSession({
      ...(draftCwd ? { cwd: draftCwd } : {}),
      ...(params?.model ? { model: params.model } : {}),
    });
    const id = snapshot.session_id;
    const settings = params?.effort ? parseEffort(params.effort) : null;
    if (settings)
      await client.request('session.update', {
        session_id: id,
        model_settings: settings,
      });
    if (draftCwd) getPrefsState().rememberCwd(draftCwd);
    getUiState().setDraftCwd(connectionId, null);
    getUiState().setDraftParams(connectionId, { model: null, effort: null });
    return id;
  };

  const submit = async (kind: 'steer' | 'follow_up') => {
    const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
    const value = current.text;
    if (!value.trim() && !current.images.length) return;
    if (!connected || sending) return;
    if (!sessionId && localDraft && !draftCwd) {
      setError({ text: '先选择执行目录', code: null, detail: null });
      return;
    }
    const slash =
      !value.startsWith('!') && current.images.length === 0
        ? parseSlash(value)
        : null;
    if (slash) {
      const spec = registry.bySlash(slash.name) as unknown as
        CommandSpec<never> | undefined;
      if (spec) {
        await executeCommand(spec, slash.rawArgs);
        return;
      }
      // 没有这个命令：作为普通文本发送（以 / 开头的路径不会被吞掉）。
    }
    if (current.images.length && !imagesOk) {
      setImageError('当前模型不支持图片，请移除图片或切换模型');
      return;
    }
    setSending(true);
    setError(null);
    history.current = null;
    try {
      const target = await ensureSession();
      if (value.startsWith('!')) {
        const command = value.slice(1).trim();
        if (command)
          await client.request('shell.run', { session_id: target, command });
      } else {
        await client.submit(target, draftContentOf(current), {
          kind: running ? kind : 'steer',
        });
      }
      setDraftStore(draftKey(connectionId, target), EMPTY_DRAFT);
      if (target !== sessionId) {
        setDraftStore(key, EMPTY_DRAFT);
        await host.openSession(target);
        refreshSessions(client);
      }
      setImageError(null);
    } catch (failure) {
      setError(describeError(failure));
    } finally {
      setSending(false);
    }
  };

  const interrupt = async () => {
    if (!session || !running || interrupting) return;
    setInterrupting(true);
    try {
      const runId = session.status.run_id;
      const { withdrawn } = await client.request('session.interrupt', {
        session_id: session.sessionId,
        ...(runId ? { run_id: runId } : {}),
      });
      if (withdrawn.length) {
        // 撤回的输入以空行连接，放到当前草稿之前；图片并入附件条。
        const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
        const texts = withdrawn
          .map((input) => contentText(input.content))
          .filter(Boolean);
        const images: Attachment[] = withdrawn.flatMap((input) =>
          typeof input.content === 'string'
            ? []
            : input.content.flatMap((part, index) =>
                part.type === 'image_url'
                  ? [
                      {
                        id: `${input.id}-${index}`,
                        name: `图片 ${index + 1}`,
                        url:
                          typeof part.image_url === 'string'
                            ? part.image_url
                            : part.image_url.url,
                        bytes: 0,
                      },
                    ]
                  : [],
              ),
        );
        const merged = [...texts, current.text].filter(Boolean).join('\n\n');
        setDraft({ text: merged, images: [...images, ...current.images] });
        pendingSelection.current = [merged.length, merged.length];
      }
      textarea.current?.focus();
    } catch (failure) {
      setError(describeError(failure));
    }
  };
  useEffect(() => {
    if (!running) setInterrupting(false);
  }, [running]);

  // 全局 esc：没有任何浮层、菜单或对话框时中断当前运行（关闭浮层后 300ms 内不中断）。
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing)
        return;
      if (
        document.querySelector(
          '[role="dialog"], [role="menu"], [role="alertdialog"]',
        )
      )
        return;
      if (Date.now() - getUiState().dismissedAt < ESC_GUARD_MS) return;
      if (running) void interrupt();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  const accept = async (item: Suggestion, submitAfter: boolean) => {
    const match = completion.state.match;
    if (!match || item.disabled) return;
    const kind = completion.state.provider?.kind;
    const value = draft.text;
    if (kind === 'command') {
      const spec = registry
        .list()
        .find(
          (candidate) => `/${candidate.slash}` === item.label,
        ) as unknown as CommandSpec<never> | undefined;
      const param = (spec as unknown as CommandSpec<AppCommandHost> | undefined)
        ?.param;
      if (spec && param?.kind === 'text' && !param.optional) {
        const initial = param.initial?.(host) ?? '';
        const prefix = `/${spec.slash} `;
        setText(prefix + initial, [
          prefix.length,
          prefix.length + initial.length,
        ]);
        return;
      }
      if (spec && submitAfter && item.submit) {
        await executeCommand(spec, '');
        return;
      }
      setText(item.insert + (item.insert.endsWith(' ') ? '' : ' '));
      return;
    }
    if (kind === 'option') {
      const head = /^\/([a-z-]+) /.exec(value);
      const spec = head
        ? (registry.bySlash(head[1]!) as unknown as
            CommandSpec<never> | undefined)
        : undefined;
      if (spec && submitAfter) {
        options.reset();
        await executeCommand(spec, item.insert);
        return;
      }
      setText(`${head?.[0] ?? ''}${item.insert}`);
      return;
    }
    const next =
      value.slice(0, match.from) + item.insert + value.slice(match.to);
    const caret = match.from + item.insert.length;
    setText(next, [caret, caret]);
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    const open = completion.visible;
    if (open) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault();
        completion.move(event.key === 'ArrowDown' ? 1 : -1);
        return;
      }
      if (
        (event.key === 'Enter' && !event.shiftKey && !primaryModifier(event)) ||
        event.key === 'Tab'
      ) {
        const item = completion.activeItem;
        if (item) {
          event.preventDefault();
          void accept(item, event.key === 'Enter');
          return;
        }
        if (event.key === 'Tab') return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        options.reset();
        completion.dismiss();
        getUiState().markDismissed();
        return;
      }
    }
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault();
      void submit(primaryModifier(event) ? 'follow_up' : 'steer');
      return;
    }
    // 输入历史：输入框为空或正在浏览历史时 ↑/↓。
    if (
      (event.key === 'ArrowUp' || event.key === 'ArrowDown') &&
      !event.shiftKey &&
      !open
    ) {
      const sent = sentHistory(session);
      const browsing = history.current;
      if (!browsing && (draft.text !== '' || event.key === 'ArrowDown')) return;
      if (!sent.length) return;
      event.preventDefault();
      const index = browsing
        ? browsing.index + (event.key === 'ArrowUp' ? -1 : 1)
        : sent.length - 1;
      if (index >= sent.length) {
        setText(browsing?.saved ?? '');
        history.current = null;
        return;
      }
      const clamped = Math.max(0, index);
      history.current = {
        index: clamped,
        saved: browsing?.saved ?? draft.text,
      };
      setText(sent[clamped]!);
    }
  };

  const addFiles = async (files: readonly File[]) => {
    const images = files.filter(
      (file) => file.type.startsWith('image/') || file.name,
    );
    if (!images.length) return;
    if (!imagesOk) {
      setImageError('当前模型不支持图片');
      return;
    }
    const added: Attachment[] = [];
    for (const file of images) {
      const problem = checkImage(file);
      if (problem) {
        setImageError(problem);
        continue;
      }
      added.push(await readImage(file));
    }
    if (added.length) {
      const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
      setDraft({ ...current, images: [...current.images, ...added] });
      setImageError(null);
    }
  };

  const hasContent = draft.text.trim() !== '' || draft.images.length > 0;
  const blockedByCwd = !sessionId && localDraft && !draftCwd;
  const sendDisabled = !hasContent || !connected || sending || blockedByCwd;
  const placeholder = shell
    ? '运行命令，结果会交给模型'
    : running
      ? `追加消息，${isMac() ? '⌘' : 'Ctrl+'}↩ 排在本轮之后`
      : '给 Ello 发消息，/ 查看命令';
  const hint = shell
    ? '↩ 运行'
    : running
      ? `↩ 追加 · ${isMac() ? '⌘↩' : 'Ctrl+↩'} 排队`
      : '↩ 发送 · ⇧↩ 换行';
  const activeId =
    completion.visible && completion.items.length
      ? optionId(listId, completion.state.active)
      : undefined;
  const sendLabel = !connected
    ? connection === 'reconnecting'
      ? '等待重连'
      : '未连接'
    : blockedByCwd
      ? '先选择执行目录'
      : '发送';

  return (
    <div className="mx-auto w-full max-w-[calc(720rem/14+48rem/14)] px-6 pb-4">
      {error && (
        <div
          role="alert"
          className="mb-2 flex items-start gap-2 rounded-md border-l-2 border-destructive bg-card px-3 py-1.5 text-xs"
        >
          <span className="flex-1">
            {error.text}
            {error.code && (
              <span className="ml-2 font-mono text-2xs text-muted-foreground">
                {error.code}
              </span>
            )}
          </span>
          <button
            type="button"
            className="text-muted-foreground hover:text-foreground"
            aria-label="关闭错误"
            onClick={() => setError(null)}
          >
            ×
          </button>
        </div>
      )}
      <div className="relative">
        {completion.visible && (
          <CompletionList
            id={listId}
            state={completion.state}
            items={completion.items}
            onHover={completion.setActive}
            onPick={(index) => {
              const item = completion.items[index];
              if (item) void accept(item, true);
            }}
          />
        )}
        {session && <QueueStrip queue={session.queue} />}
        <div
          className={cn(
            'relative rounded-xl border bg-card shadow-sm transition-[border-color,box-shadow] duration-[120ms]',
            focused ? 'border-ring shadow-md' : 'border-input',
            shell && 'border-dashed',
            dragging && 'border-dashed border-ring',
          )}
          onDragOver={(event) => {
            if (event.dataTransfer.types.includes('Files')) {
              event.preventDefault();
              setDragging(true);
            }
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={(event) => {
            event.preventDefault();
            setDragging(false);
            void addFiles([...event.dataTransfer.files]);
          }}
        >
          <Attachments
            images={draft.images}
            error={imageError}
            unsupported={draft.images.length > 0 && !imagesOk}
            onRemove={(id) =>
              setDraft({
                ...draft,
                images: draft.images.filter((image) => image.id !== id),
              })
            }
          />
          <div className="flex items-end gap-2 py-2 pr-2 pl-3">
            {shell && (
              <span className="mb-1.5 shrink-0 rounded-sm bg-secondary px-1.5 font-mono text-2xs text-secondary-foreground">
                Shell
              </span>
            )}
            <textarea
              ref={textarea}
              aria-label="消息"
              rows={1}
              value={draft.text}
              placeholder={placeholder}
              aria-autocomplete="list"
              aria-controls={completion.visible ? listId : undefined}
              aria-expanded={completion.visible}
              aria-activedescendant={activeId}
              role="combobox"
              onChange={(event) => {
                history.current = null;
                setDraft({ ...draft, text: event.target.value });
                setCursor(event.target.selectionStart);
              }}
              onSelect={(event) =>
                setCursor(event.currentTarget.selectionStart)
              }
              onKeyDown={onKeyDown}
              onFocus={() => setFocused(true)}
              onBlur={() => setFocused(false)}
              onPaste={(event) => {
                const files = [...event.clipboardData.files];
                if (files.length) {
                  event.preventDefault();
                  void addFiles(files);
                }
              }}
              className="max-h-[40vh] min-h-[calc(22rem/14)] flex-1 resize-none bg-transparent py-1 text-base leading-[1.57] outline-none placeholder:text-muted-foreground"
            />
            {hasContent && (
              <span
                aria-hidden
                className="mb-2 hidden shrink-0 text-2xs text-muted-foreground @[480px]:inline [@media(min-width:480px)]:inline"
              >
                {hint}
              </span>
            )}
            {running && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    aria-label={interrupting ? '正在中断' : '中断'}
                    disabled={interrupting}
                    onClick={() => void interrupt()}
                    className="flex size-8 shrink-0 items-center justify-center rounded-md bg-secondary text-secondary-foreground hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-60"
                  >
                    {interrupting ? (
                      <Loader2 className="size-4 animate-spin" />
                    ) : (
                      <Square className="size-3.5 fill-current" />
                    )}
                  </button>
                </TooltipTrigger>
                <TooltipContent>
                  {interrupting ? '正在中断' : '中断 esc'}
                </TooltipContent>
              </Tooltip>
            )}
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={sendLabel}
                  disabled={sendDisabled}
                  onClick={() => void submit('steer')}
                  className={cn(
                    'flex size-8 shrink-0 items-center justify-center rounded-md transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring',
                    sendDisabled
                      ? 'bg-muted text-muted-foreground'
                      : 'bg-primary text-primary-foreground hover:bg-primary/90',
                  )}
                >
                  {sending ? (
                    <Loader2 className="size-4 animate-spin" />
                  ) : (
                    <ArrowUp className="size-4" />
                  )}
                </button>
              </TooltipTrigger>
              <TooltipContent>{sendLabel}</TooltipContent>
            </Tooltip>
          </div>
        </div>
      </div>
      <div className="mt-1.5 flex items-center gap-1.5 px-1">
        <AddImageButton
          disabled={!imagesOk}
          reason={imagesOk ? null : '当前模型不支持图片'}
          onClick={() => fileInput.current?.click()}
        />
        <input
          ref={fileInput}
          type="file"
          accept={IMAGE_TYPES.join(',')}
          multiple
          hidden
          onChange={(event) => {
            void addFiles([...(event.target.files ?? [])]);
            event.target.value = '';
          }}
        />
        {!sessionId && localDraft && (
          <CwdPicker
            cwd={draftCwd}
            recent={recentCwds}
            canPick={canPickFolder}
            onSelect={(path) => onDraftCwd?.(path)}
            onPick={() => onPickFolder?.()}
          />
        )}
        <span className="flex-1" />
        <EffortPill
          level={effort}
          disabled={!connected}
          onSelect={(level) => {
            const spec = registry.get(
              'session.effort',
            ) as unknown as CommandSpec<never>;
            void executeCommand(spec, level, true);
          }}
        />
        <ModelPill
          model={modelName}
          models={models}
          disabled={!connected}
          onSelect={(model) => {
            const spec = registry.get(
              'session.model',
            ) as unknown as CommandSpec<never>;
            void executeCommand(spec, model, true);
          }}
        />
      </div>
    </div>
  );
}

function draftContentOf(draft: Draft) {
  if (!draft.images.length) return draft.text;
  return [
    ...(draft.text.trim() ? [{ type: 'text' as const, text: draft.text }] : []),
    ...draft.images.map((image) => ({
      type: 'image_url' as const,
      image_url: { url: image.url },
    })),
  ];
}
