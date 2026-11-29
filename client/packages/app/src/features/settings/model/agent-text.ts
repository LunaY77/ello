import type { Agent } from '@/lib/api';

/** 运行环境：用人话，不只显示 `harness` 的原值。 */
export function runsOn(harness: string): string {
  if (harness === 'native') return '原生（Ello 自己的运行时）';
  if (harness === 'claude-code')
    return 'Claude Code（每次任务起一个 claude 子进程）';
  if (harness === 'antigravity')
    return 'Antigravity（每次任务起一个 agy 子进程）';
  return harness;
}

/** 执行边界能碰什么，按契约 §6.3 的说法。 */
export function boundaryReach(boundary: string): string {
  if (boundary === 'workspace')
    return '工作区：文件工具只能读写工作区和授权的目录，子进程只拿到白名单里的环境变量；bash 不受这条限制。';
  if (boundary === 'full')
    return '完全访问：文件工具不检查路径，子进程拿到服务的全部环境变量（去掉明确列出的密钥）。';
  return boundary;
}

/** 用的模型。外部 Harness 上的 Agent 由它自己的配置决定。 */
export function modelText(agent: Agent): string {
  if (agent.harness === 'claude-code') return 'Claude Code 自己的配置决定';
  if (agent.harness === 'antigravity') return 'Antigravity 自己的配置决定';
  if (!agent.resolved_model) return '现在解析不出来（模型配置出错时会这样）';
  return agent.resolved_model;
}

/** 定义里 `model` 写的角色名或模型名；解析结果相同或没有写时为 null。 */
export function modelDeclared(agent: Agent): string | null {
  if (agent.harness === 'claude-code' || agent.harness === 'antigravity')
    return null;
  if (!agent.model || agent.model === agent.resolved_model) return null;
  return agent.model;
}

/** 能不能被主助手分派。主助手自己不能被分派，它是你说话的对象。 */
export function delegableText(agent: Agent): string {
  if (agent.name === FACADE)
    return '主助手：你说的话都进它的会话，只有它能给你发消息、设定时器和分派';
  return agent.delegable ? '主助手可以分派给它' : '主助手不能分派给它';
}

/** 主助手 Agent 的名字（契约 §6.2）。 */
export const FACADE = 'ello';

/** 主助手排最前，其余保持服务给的顺序。 */
export function orderAgents(agents: readonly Agent[]): Agent[] {
  return [
    ...agents.filter((agent) => agent.name === FACADE),
    ...agents.filter((agent) => agent.name !== FACADE),
  ];
}
