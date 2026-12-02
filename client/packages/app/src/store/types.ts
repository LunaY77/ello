import type { StateCreator } from 'zustand';

export type StoreSetter<T> = Parameters<StateCreator<T>>[0];

export type SliceCreator<TStore, TSlice> = StateCreator<TStore, [], [], TSlice>;

/** 输入框或待发消息里的附件：预览可使用 ObjectURL（仅内存）或 data URL。 */
export interface Attachment {
  id: string;
  kind: 'image' | 'file';
  name: string;
  mediaType: string;
  /** 预览 URL（ObjectURL 或 data URL）。 */
  url: string;
  /** 原始 base64 或纯文本载荷（若由 FileReader 预读）；可选。 */
  data?: string;
  bytes: number;
}

/** 网页元素原地批注条目（由内嵌浏览器 Closed Shadow DOM 浮窗提交，附着在会话草稿顶部）。 */
export interface BrowserElementComment {
  id: string;
  url: string;
  pageTitle: string;
  faviconUrl?: string;
  tagName: string;
  cssSelector: string;
  textSnippet: string;
  rect?: {
    x: number;
    y: number;
    width: number;
    height: number;
  };
  comment: string;
  screenshotDataUrl?: string;
  createdAt: string;
}
