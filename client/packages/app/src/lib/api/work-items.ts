/**
 * Work Items 控制面兼容类型别名（底层 100% 复用 `schema.d.ts` 真契约类型，禁止重复定义同名符号）。
 */
import type {
  CreateWorkItemCommentInput,
  CreateWorkItemInput,
  UpdateWorkItemInput,
  WorkItemCommentView,
  WorkItemLinkView,
  WorkItemQuery,
} from './types';

export type WorkItemLink = WorkItemLinkView;
export type WorkItemComment = WorkItemCommentView;
export type WorkItemListQuery = WorkItemQuery;
export type CreateWorkItemRequest = CreateWorkItemInput;
export type PatchWorkItemRequest = UpdateWorkItemInput;
export type CreateWorkItemCommentRequest = CreateWorkItemCommentInput;

export interface GitDiscardRequest {
  paths: string[];
  repo_path?: string | null;
}
