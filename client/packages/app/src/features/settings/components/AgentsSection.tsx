import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';

import {
  boundaryReach,
  delegableText,
  FACADE,
  modelDeclared,
  modelText,
  orderAgents,
  runsOn,
} from '../model/agent-text';

import { Fact, Facts, Page, ReadGate, WhereToChange } from './SettingsParts';

import { queryKeys, useShell } from '@/features/connection';
import type { Agent } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { cn } from '@/utils/cn';

/** 工具多于这么多个时折叠，点开看全部。 */
const TOOLS_SHOWN = 6;

/** 设置里的“Agent”：服务里定义了哪些 Agent，各自运行环境、能碰什么、用什么模型。只读。 */
export function AgentsSection() {
  const shell = useShell();
  const query = useQuery({
    queryKey: queryKeys.agents(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listAgents(signal);
    },
    enabled: shell !== null,
  });
  const status = query.isError ? 'error' : query.data ? 'ready' : 'loading';
  const items = orderAgents(query.data?.items ?? []);
  return (
    <Page
      title="Agent"
      intro="Agent 是一份定义出来的角色。你只和主助手 ello 说话，它把事情分派给别的 Agent。"
    >
      <ReadGate
        status={status}
        what="Agent 列表"
        onRetry={() => void query.refetch()}
      >
        {items.length ? (
          <ul className="flex flex-col gap-3" aria-label="Agent 列表">
            {items.map((agent) => (
              <AgentCard key={agent.name} agent={agent} />
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">服务里没有定义任何 Agent。</p>
        )}
      </ReadGate>
      <WhereToChange>
        这里只读。Agent 的定义是服务所在机器上用户目录（默认 ~/.ello）的 agents/
        下的 Markdown
        文件，新增或修改后重启服务才会生效；同名文件整份取代内置的那个。
      </WhereToChange>
    </Page>
  );
}

function AgentCard({ agent }: { agent: Agent }) {
  const declared = modelDeclared(agent);
  return (
    <li
      aria-label={agent.name}
      className="flex flex-col gap-2.5 rounded-lg border border-border px-4 py-3"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-mono text-sm font-medium">{agent.name}</h3>
        {agent.name === FACADE && <Badge tone="accent">主助手</Badge>}
        <Badge>{agent.origin === 'user' ? '自定义' : '内置'}</Badge>
      </div>
      <p>{agent.description}</p>
      <Facts>
        <Fact label="运行环境">{runsOn(agent.harness)}</Fact>
        <Fact label="执行边界">{boundaryReach(agent.boundary)}</Fact>
        <Fact label="额外授权">
          {agent.boundary === 'full'
            ? '不需要，完全访问不限目录'
            : agent.grants.length
              ? agent.grants.join('、')
              : '没有'}
        </Fact>
        <Fact label="模型">
          {modelText(agent)}
          {declared && (
            <span className="ml-1.5 text-xs text-muted-foreground">
              定义里写的是 {declared}
            </span>
          )}
        </Fact>
        <Fact label="工具">
          <Tools agent={agent} />
        </Fact>
        <Fact label="分派">{delegableText(agent)}</Fact>
        <Fact label="来源" mono={agent.origin === 'user'}>
          {agent.origin === 'user'
            ? agent.path
            : `内置的 ${harnessText(agent.harness)} Agent`}
        </Fact>
      </Facts>
    </li>
  );
}

function Tools({ agent }: { agent: Agent }) {
  const [open, setOpen] = useState(false);
  if (agent.harness === 'claude-code') return <>Claude Code 自带的工具</>;
  if (agent.harness === 'antigravity') return <>Antigravity 自带的工具</>;
  const tools = agent.tools ?? [];
  if (!tools.length) return <>没有</>;
  const shown = open ? tools : tools.slice(0, TOOLS_SHOWN);
  return (
    <span className="flex flex-wrap items-center gap-1">
      {shown.map((tool) => (
        <code key={tool} className="rounded bg-muted px-1.5 py-0.5 text-2xs">
          {tool}
        </code>
      ))}
      {tools.length > TOOLS_SHOWN && (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => {
            setOpen(!open);
          }}
          className="rounded-sm text-xs text-muted-foreground underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring"
        >
          {open ? '收起' : `还有 ${tools.length - TOOLS_SHOWN} 个`}
        </button>
      )}
    </span>
  );
}

function Badge({ children, tone }: { children: string; tone?: 'accent' }) {
  return (
    <span
      className={cn(
        'rounded-full px-2 py-0.5 text-2xs',
        tone === 'accent'
          ? 'bg-accent font-medium text-accent-foreground'
          : 'bg-muted text-muted-foreground',
      )}
    >
      {children}
    </span>
  );
}
