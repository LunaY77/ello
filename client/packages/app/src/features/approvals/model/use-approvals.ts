import { useEffect } from 'react';

import { useShell } from '@/features/connection';
import { shellSelectors, useShellStore } from '@/store/shell';

/** 声明“我在看审批”：外壳开始读待回答与历史，并跟着 `approval` 变化更新；不再看时释放。 */
export function useWatchApprovals() {
  const shell = useShell();
  useEffect(() => shell?.watchApprovals(), [shell]);
  return useShellStore(shellSelectors.approvals);
}
