/**
 * 默认工作目录 ID 的轻量本地持久化工具。
 * 后端 `ProjectPatchRequest` 暂无 `is_default` 字段，且本波次与并行分支 F2 保持对 `store/prefs.ts` 的严格边界隔离，
 * 因此以独立键 `ello.defaultWorkspaceId` 实现跨刷新持久化（后续可无损并入 `store/prefs.ts` 或后端字段）。
 */
export const DEFAULT_WORKSPACE_STORAGE_KEY = 'ello.defaultWorkspaceId';

export function readDefaultWorkspaceId(): string | null {
  if (typeof window === 'undefined') return null;
  try {
    const raw = window.localStorage.getItem(DEFAULT_WORKSPACE_STORAGE_KEY);
    return raw && raw.trim().length > 0 ? raw.trim() : null;
  } catch {
    return null;
  }
}

export function writeDefaultWorkspaceId(projectId: string | null): void {
  if (typeof window === 'undefined') return;
  try {
    if (!projectId) {
      window.localStorage.removeItem(DEFAULT_WORKSPACE_STORAGE_KEY);
    } else {
      window.localStorage.setItem(DEFAULT_WORKSPACE_STORAGE_KEY, projectId);
    }
  } catch {
    // 隐私模式或禁用存储时静默降级
  }
}
