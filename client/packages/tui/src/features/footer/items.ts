import { basename } from 'node:path';

import type { ConnectionState, SessionState } from '@ello/client';
import type { ModelList } from '@ello/protocol';

import type { FooterItem } from './layout';

import { formatTokens, tildify } from '@/lib/text/format';

export interface FooterInput {
  session: SessionState | null;
  models: ModelList | null;
  connection: ConnectionState;
  defaultAgent: string | null;
  home: string;
  transient: string | null;
  /** composer 当前文本：`!` 开头时提示 shell 模式。 */
  composer: string;
  suggestions: boolean;
}

/** §7.3 的条目：transient、connection、hint、model、context、cache、tokens、agent、cwd。 */
export function footerItems(input: FooterInput): FooterItem[] {
  const items: FooterItem[] = [];
  const { session } = input;
  if (input.transient)
    items.push({
      id: 'transient',
      side: 'left',
      priority: 0,
      variants: [input.transient],
      tone: 'warning',
    });
  if (
    input.connection.status === 'reconnecting' ||
    input.connection.status === 'connecting'
  ) {
    items.push({
      id: 'connection',
      side: 'left',
      priority: 1,
      variants: ['reconnecting…'],
      tone: 'warning',
    });
  } else if (
    input.connection.status === 'closed' ||
    input.connection.status === 'unavailable'
  ) {
    items.push({
      id: 'connection',
      side: 'left',
      priority: 1,
      variants: ['offline'],
      tone: 'error',
    });
  }
  items.push({ id: 'hint', side: 'left', priority: 4, variants: hint(input) });
  if (!session) return items;
  const ref = session.params.model;
  const model =
    input.models && ref in input.models.roles
      ? (input.models.roles[ref] ?? ref)
      : ref;
  const effort = effortLabel(session, input.models);
  const short = model.replace(/^[^:/]+[:/]/, '');
  items.push({
    id: 'model',
    side: 'right',
    priority: 2,
    variants: effort
      ? [`${model} · ${effort}`, `${short} · ${effort}`, short]
      : [model, short],
    tone: 'text',
  });
  const usage = session.usage;
  const { tokens, window } = usage.context;
  if (window) {
    const ratio = Math.round((tokens / window) * 100);
    items.push({
      id: 'context',
      side: 'right',
      priority: 3,
      variants: [
        `ctx ${ratio}% (${formatTokens(tokens)}/${formatTokens(window)})`,
        `ctx ${ratio}%`,
      ],
      ...(ratio >= 95
        ? { tone: 'error' as const }
        : ratio >= 80
          ? { tone: 'warning' as const }
          : {}),
    });
  } else if (tokens > 0) {
    items.push({
      id: 'context',
      side: 'right',
      priority: 3,
      variants: [`ctx ${formatTokens(tokens)}`],
    });
  }
  const total = usage.total;
  if (total.prompt_tokens > 0) {
    items.push({
      id: 'cache',
      side: 'right',
      priority: 5,
      variants: [
        `cache ${Math.round((total.cache_read_tokens / total.prompt_tokens) * 100)}%`,
      ],
    });
    items.push({
      id: 'tokens',
      side: 'right',
      priority: 6,
      variants: [
        `↑${formatTokens(total.prompt_tokens)} ↓${formatTokens(total.completion_tokens)}`,
        `↑${formatTokens(total.prompt_tokens)}`,
      ],
    });
  }
  if (input.defaultAgent !== null && session.agent !== input.defaultAgent) {
    items.push({
      id: 'agent',
      side: 'right',
      priority: 7,
      variants: [session.agent.split('/').at(-1)!.replace(/\.md$/, '')],
    });
  }
  items.push({
    id: 'cwd',
    side: 'right',
    priority: 8,
    variants: [tildify(session.cwd, input.home), basename(session.cwd)],
  });
  return items;
}

function hint(input: FooterInput): string[] {
  if (input.suggestions) return ['tab to accept · esc to dismiss'];
  if (input.composer.startsWith('!') && input.session)
    return [`enter to run in ${basename(input.session.cwd)}`];
  if (input.session && input.session.status.state !== 'idle')
    return ['tab to queue · esc to interrupt', 'tab to queue'];
  return ['? for shortcuts'];
}

/** 会话覆盖了推理强度时为它（none 显示为 off）；没有覆盖时为当前模型档案的 reasoning_effort。 */
export function effortLabel(
  session: SessionState,
  models: ModelList | null,
): string | null {
  const effort = session.params.model_settings.reasoning_effort;
  if (effort !== null) return effort === 'none' ? 'off' : effort;
  if (!models) return null;
  const ref = session.params.model;
  const name = ref in models.roles ? models.roles[ref] : ref;
  return (
    models.models.find((model) => model.name === name)?.reasoning_effort ?? null
  );
}
