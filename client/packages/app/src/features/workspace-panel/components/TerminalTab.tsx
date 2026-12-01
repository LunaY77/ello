import { PtyTerminalPane } from './PtyTerminalPane';

import { useShell, useWorkbench } from '@/features/connection';

export interface TerminalTabProps {
  sessionId: string | null;
}

/** 右侧工作区可选的终端标签页：复用真实 @xterm/xterm + WS PTY 传输引擎。 */
export function TerminalTab({ sessionId }: TerminalTabProps) {
  const shell = useShell();
  const { data: workbench } = useWorkbench();

  const meta = sessionId ? workbench?.sessionMeta[sessionId] : undefined;
  const project = meta?.projectId
    ? workbench?.projects.find((p) => p.id === meta.projectId)
    : workbench?.projects[0];
  const workspacePath = project?.path ?? '~/code/ello';
  const branch = meta?.branch ?? 'master';

  return (
    <PtyTerminalPane
      paneId={`right-tab-${sessionId ?? 'default'}`}
      cwd={workspacePath}
      branch={branch}
      runCommand={
        shell ? (cmd) => shell.api.runTerminalCommand(cmd) : undefined
      }
    />
  );
}
