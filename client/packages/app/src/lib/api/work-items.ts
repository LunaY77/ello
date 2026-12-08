/**
 * Work Items 控制面轻量类型定义（严格对齐 `docs/contracts/work-items-openapi.md`）。
 * 严禁修改 `schema.d.ts`（防与后端 PR #71/#79 冲突），独立维护前端消费类型。
 */

export type WorkItemStatus =
  'planned' | 'in_progress' | 'needs_you' | 'waiting' | 'done' | 'cancelled';

export type WorkItemPriority = 'p0' | 'p1' | 'p2' | 'p3';

export type WorkItemLinkKind =
  | 'session'
  | 'inbox_item'
  | 'swarm_task'
  | 'swarm_dispatch'
  | 'github_pr'
  | 'github_issue'
  | 'browser_tab'
  | 'worktree'
  | 'url';

export interface WorkItemProgressSummary {
  total: number;
  done: number;
  in_progress: number;
  needs_you: number;
  waiting: number;
  cancelled: number;
}

export interface WorkItemLink {
  id: string;
  item_id: string;
  link_kind: WorkItemLinkKind;
  target_ref: string;
  inbox_item_id: string | null;
  label: string;
  created_at: string;
}

export interface WorkItemView {
  id: string;
  parent_item_id: string | null;
  parent_title?: string | null;
  depth: number;
  owner_bot_id: string;
  owner_bot_handle: string;
  origin_bot_id: string | null;
  origin_bot_handle: string | null;
  project_id: string | null;
  worktree_id: string | null;
  worktree_branch: string | null;
  session_id: string | null;
  swarm_task_id: string | null;
  title: string;
  description: string;
  done_means: string;
  status: WorkItemStatus;
  waiting_note: string | null;
  priority: WorkItemPriority;
  pending_inbox_count: number;
  pending_inbox_ids: string[];
  blocked_by_item_ids: string[];
  progress: WorkItemProgressSummary;
  links?: WorkItemLink[];
  revision: number;
  created_at: string;
  updated_at: string;
  closed_at: string | null;
}

export interface WorkItemDependencyView {
  item_id: string;
  depends_on_item_id: string;
  created_at: string;
}

export interface WorkItemDetailView extends WorkItemView {
  children?: WorkItemView[];
  dependencies?: WorkItemDependencyView[];
}

export interface CreateWorkItemRequest {
  owner_bot_id: string;
  title: string;
  parent_item_id?: string | null;
  origin_bot_id?: string | null;
  project_id?: string | null;
  worktree_id?: string | null;
  session_id?: string | null;
  swarm_task_id?: string | null;
  description?: string;
  done_means?: string;
  status?: WorkItemStatus;
  waiting_note?: string | null;
  priority?: WorkItemPriority;
  depends_on_item_ids?: string[];
}

export interface WorkItemListResponse {
  items: WorkItemView[];
  next_cursor: string | null;
  has_more: boolean;
}

export interface WorkItemListQuery {
  status?: WorkItemStatus;
  owner_bot_id?: string;
  origin_bot_id?: string;
  project_id?: string;
  parent_item_id?: string;
  root_only?: boolean;
  q?: string;
  cursor?: string | null;
  limit?: number;
}

export interface PatchWorkItemRequest {
  expected_revision: number;
  title?: string;
  description?: string;
  done_means?: string;
  status?: WorkItemStatus;
  waiting_note?: string | null;
  priority?: WorkItemPriority;
  owner_bot_id?: string;
  parent_item_id?: string | null;
}

export type WorkItemCommentAuthorKind = 'user' | 'bot' | 'system';

export interface WorkItemComment {
  id: string;
  item_id: string;
  author_kind: WorkItemCommentAuthorKind;
  author_bot_id: string | null;
  author_handle?: string | null;
  body: string;
  attachments_json?: string;
  created_at: string;
}

export interface WorkItemCommentListResponse {
  items: WorkItemComment[];
  next_cursor: string | null;
  has_more: boolean;
}

export interface CreateWorkItemCommentRequest {
  body: string;
  author_kind?: WorkItemCommentAuthorKind;
  author_bot_id?: string | null;
}

export interface GitDiscardRequest {
  paths: string[];
  repo_path?: string | null;
}
