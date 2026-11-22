/** 输入框里的一个附件：图片随消息作为图片内容发出，其他文件存进收件目录。 */
export interface Attachment {
  id: string;
  kind: 'image' | 'file';
  name: string;
  mediaType: string;
  /** data URL。 */
  url: string;
  bytes: number;
}

export interface Draft {
  text: string;
  attachments: readonly Attachment[];
}

/** 草稿：每个会话一份输入（刷新后丢失）。 */
export interface UiDraftsState {
  /** key 是会话 ID；新会话的草稿是 `new`。 */
  drafts: Record<string, Draft>;
}

export const EMPTY_DRAFT: Draft = { text: '', attachments: [] };

export const NEW_DRAFT = 'new';

export const initialDraftsState: UiDraftsState = {
  drafts: {},
};

/** 草稿的 key：会话 ID，新会话为 `new`。 */
export function draftKey(sessionId: string | null): string {
  return sessionId ?? NEW_DRAFT;
}
