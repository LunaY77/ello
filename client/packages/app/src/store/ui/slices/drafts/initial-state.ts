export interface Attachment {
  id: string;
  name: string;
  /** data URL。 */
  url: string;
  bytes: number;
}

export interface Draft {
  text: string;
  images: readonly Attachment[];
}

/** 草稿视图中新会话将使用的参数；null 为使用缺省。 */
export interface DraftParams {
  model: string | null;
  effort: string | null;
}

/** 草稿：每个会话一份输入（刷新后丢失），以及新会话草稿的参数与执行目录。 */
export interface UiDraftsState {
  /** key `${connectionId}/${sessionId | "new"}`。 */
  drafts: Record<string, Draft>;
  /** key 为连接 ID。 */
  draftParams: Record<string, DraftParams>;
  /** key 为连接 ID。 */
  draftCwd: Record<string, string | null>;
}

export const EMPTY_DRAFT: Draft = { text: '', images: [] };

export const initialDraftsState: UiDraftsState = {
  drafts: {},
  draftParams: {},
  draftCwd: {},
};

export function draftKey(
  connectionId: string,
  sessionId: string | null,
): string {
  return `${connectionId}/${sessionId ?? 'new'}`;
}
