import { useCallback, useEffect, useRef, useState } from 'react';

import type {
  CompletionMatch,
  CompletionProvider,
  Suggestion,
  SuggestionList,
} from '../model/completion';

import { describeError } from '@/lib/errors';

const DEBOUNCE_MS = 80;
const SLOW_MS = 300;

export interface CompletionState {
  open: boolean;
  provider: CompletionProvider | null;
  match: CompletionMatch | null;
  list: SuggestionList | null;
  active: number;
  /** 远程请求超过 300ms 仍未返回。 */
  slow: boolean;
  error: string | null;
}

const CLOSED: CompletionState = {
  open: false,
  provider: null,
  match: null,
  list: null,
  active: 0,
  slow: false,
  error: null,
};

/**
 * composer 的补全：按顺序取第一个匹配的 provider。远程 provider 停止输入 80ms 后请求、新请求取消旧请求，
 * 新结果到达前保留旧结果；esc 关闭后直到文本变化前不再打开。
 */
export function useCompletion(
  providers: readonly CompletionProvider[],
  value: string,
  cursor: number,
) {
  const [state, setState] = useState<CompletionState>(CLOSED);
  const dismissedFor = useRef<string | null>(null);
  const request = useRef<AbortController | null>(null);
  const generation = useRef(0);

  useEffect(() => {
    if (dismissedFor.current !== null && dismissedFor.current !== value)
      dismissedFor.current = null;
    if (dismissedFor.current === value) return;
    let provider: CompletionProvider | null = null;
    let match: CompletionMatch | null = null;
    for (const candidate of providers) {
      match = candidate.match(value, cursor);
      if (match) {
        provider = candidate;
        break;
      }
    }
    if (!provider || !match) {
      request.current?.abort();
      setState((previous) =>
        previous.open || previous.provider ? CLOSED : previous,
      );
      return;
    }
    const id = ++generation.current;
    const found = provider;
    const at = match;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setState((previous) =>
      previous.provider === found
        ? { ...previous, open: true, match: at }
        : { ...CLOSED, open: true, provider: found, match: at },
    );
    const run = () => {
      const slowTimer = setTimeout(() => {
        if (generation.current === id)
          setState((previous) => ({ ...previous, slow: true }));
      }, SLOW_MS);
      found
        .suggest(at.query, controller.signal)
        .then((list) => {
          if (generation.current !== id || controller.signal.aborted) return;
          const current = list.items.findIndex((item) => item.current);
          setState({
            open: true,
            provider: found,
            match: at,
            list,
            active: Math.max(0, current),
            slow: false,
            error: null,
          });
        })
        .catch((error: unknown) => {
          if (generation.current !== id || controller.signal.aborted) return;
          setState({
            open: true,
            provider: found,
            match: at,
            list: { items: [] },
            active: 0,
            slow: false,
            error: describeError(error).text,
          });
        })
        .finally(() => clearTimeout(slowTimer));
    };
    if (!found.remote) {
      run();
      return () => controller.abort();
    }
    const timer = setTimeout(run, DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
    // providers 的身份在组件生命周期内稳定。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value, cursor]);

  const items: readonly Suggestion[] = state.list?.items ?? [];
  const visible =
    state.open &&
    (items.length > 0 ||
      Boolean(state.list?.empty) ||
      state.error !== null ||
      state.slow);

  const move = useCallback(
    (delta: number) =>
      setState((previous) => {
        const count = previous.list?.items.length ?? 0;
        if (!count) return previous;
        return {
          ...previous,
          active: (previous.active + delta + count) % count,
        };
      }),
    [],
  );

  const dismiss = useCallback(() => {
    dismissedFor.current = value;
    request.current?.abort();
    setState(CLOSED);
  }, [value]);

  const setActive = useCallback(
    (active: number) => setState((previous) => ({ ...previous, active })),
    [],
  );

  return {
    state,
    items,
    visible,
    move,
    dismiss,
    setActive,
    activeItem: items[state.active] ?? null,
  };
}
