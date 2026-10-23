export const RECENT_MAX = 20;

export interface RecentSession {
  connectionId: string;
  sessionId: string;
  at: number;
}

/** 访问记录：缺省执行目录、每个连接最近打开的会话与最近访问列表。 */
export interface PrefsHistoryState {
  /** 本机新会话的缺省执行目录。 */
  lastCwd: string | null;
  /** 连接 ID -> 最近打开的会话 ID（切换连接、空路由时恢复）。 */
  lastSession: Record<string, string>;
  /** 最多 20 条，新的在前。 */
  recentSessions: RecentSession[];
}

export const initialHistoryState: PrefsHistoryState = {
  lastCwd: null,
  lastSession: {},
  recentSessions: [],
};
