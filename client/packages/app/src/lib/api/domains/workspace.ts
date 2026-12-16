import type { ApiTransport } from '../transport';
import type {
  BatchSendCodeCommentsInput,
  BatchSendCodeCommentsResponse,
  CodeComment,
  CodeCommentListResponse,
  CreateCodeCommentInput,
  FileContentResponse,
  GitCheckpointRestoreResult,
  GitCheckpointResult,
  GitCommitRequest,
  GitCommitResult,
  GitDiffResult,
  GitDiscardResult,
  GitHunkPatchRequest,
  GitMergeRequest,
  GitMergeResult,
  GitPushRequest,
  GitPushResult,
  GitStageRequest,
  GitStatusResult,
  PrListResult,
  SearchMode,
  SearchResponse,
  TreeResponse,
  UpdateCodeCommentInput,
  WriteFileContentRequest,
} from '../types';
import type { GitDiscardRequest } from '../work-items';

/**
 * 工作区研发工具接口（按 `worktree_id` 懒加载）：
 * 文件树/读写/搜索、Git 状态/Diff/暂存/提交/合并/推送/Checkpoint、PR 列表与代码评审评论。
 */
export function createWorkspaceApi(transport: ApiTransport) {
  return {
    getWorktreeTree: (
      worktreeId: string,
      query: { path?: string; depth?: number; include_ignored?: boolean } = {},
      signal?: AbortSignal,
    ): Promise<TreeResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{worktree_id}/tree', {
          params: { path: { worktree_id: worktreeId }, query },
          signal,
        }),
      );
    },

    getWorktreeFile: (
      worktreeId: string,
      path: string,
      signal?: AbortSignal,
    ): Promise<FileContentResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{worktree_id}/files/content', {
          params: { path: { worktree_id: worktreeId }, query: { path } },
          signal,
        }),
      );
    },

    putWorktreeFile: (
      worktreeId: string,
      body: WriteFileContentRequest,
      signal?: AbortSignal,
    ): Promise<FileContentResponse> => {
      return transport.unwrap(
        transport.client.PUT('/v1/worktrees/{worktree_id}/files/content', {
          params: { path: { worktree_id: worktreeId } },
          body,
          signal,
        }),
      );
    },

    searchWorktree: (
      worktreeId: string,
      query: {
        mode?: SearchMode;
        q: string;
        case_sensitive?: boolean;
        whole_word?: boolean;
        limit?: number;
      },
      signal?: AbortSignal,
    ): Promise<SearchResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{worktree_id}/search', {
          params: { path: { worktree_id: worktreeId }, query },
          signal,
        }),
      );
    },

    getWorktreeGitStatus: (
      wid: string,
      repoPath?: string,
      signal?: AbortSignal,
    ): Promise<GitStatusResult> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{wid}/git/status', {
          params: {
            path: { wid },
            query: repoPath ? { repo_path: repoPath } : {},
          },
          signal,
        }),
      );
    },

    getWorktreeGitDiff: (
      wid: string,
      query: {
        scope?: string;
        repo_path?: string;
        base_ref?: string;
        exclude_tests?: boolean;
        path?: string;
        include_hunks?: boolean;
      } = {},
      signal?: AbortSignal,
    ): Promise<GitDiffResult> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{wid}/git/diff', {
          params: { path: { wid }, query },
          signal,
        }),
      );
    },

    stageWorktreeFiles: (
      wid: string,
      body: GitStageRequest,
      signal?: AbortSignal,
    ): Promise<GitStatusResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/stage', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    unstageWorktreeFiles: (
      wid: string,
      body: GitStageRequest,
      signal?: AbortSignal,
    ): Promise<GitStatusResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/unstage', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    discardWorktreeFiles: (
      wid: string,
      body: GitDiscardRequest,
      signal?: AbortSignal,
    ): Promise<GitStatusResult> => {
      return transport.requestJson<GitStatusResult>(
        'POST',
        `/v1/worktrees/${encodeURIComponent(wid)}/git/discard`,
        { body, signal },
      );
    },

    stageWorktreeHunk: (
      wid: string,
      body: GitHunkPatchRequest,
      signal?: AbortSignal,
    ): Promise<GitStatusResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/hunks/stage', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    unstageWorktreeHunk: (
      wid: string,
      body: GitHunkPatchRequest,
      signal?: AbortSignal,
    ): Promise<GitStatusResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/hunks/unstage', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    discardWorktreeHunk: (
      wid: string,
      body: GitHunkPatchRequest,
      signal?: AbortSignal,
    ): Promise<GitDiscardResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/hunks/discard', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    commitWorktree: (
      wid: string,
      body: GitCommitRequest,
      signal?: AbortSignal,
    ): Promise<GitCommitResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/commit', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    mergeWorktree: (
      wid: string,
      body: GitMergeRequest,
      signal?: AbortSignal,
    ): Promise<GitMergeResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/merge', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    pushWorktree: (
      wid: string,
      body: Partial<GitPushRequest> = {},
      signal?: AbortSignal,
    ): Promise<GitPushResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/push', {
          params: { path: { wid } },
          body: {
            remote: body.remote ?? 'origin',
            branch: body.branch ?? null,
            set_upstream: body.set_upstream ?? false,
            force_with_lease: body.force_with_lease ?? false,
            repo_path: body.repo_path ?? null,
          },
          signal,
        }),
      );
    },

    createWorktreeCheckpoint: (
      wid: string,
      message = 'checkpoint',
      repoPath?: string,
      signal?: AbortSignal,
    ): Promise<GitCheckpointResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/checkpoints', {
          params: { path: { wid } },
          body: { message, repo_path: repoPath ?? null },
          signal,
        }),
      );
    },

    restoreWorktreeCheckpoint: (
      wid: string,
      checkpointRef: string,
      options: {
        repoPath?: string;
        cleanUntracked?: boolean;
        createBackup?: boolean;
      } = {},
      signal?: AbortSignal,
    ): Promise<GitCheckpointRestoreResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/git/restore', {
          params: { path: { wid } },
          body: {
            checkpoint_ref: checkpointRef,
            clean_untracked: options.cleanUntracked ?? false,
            create_backup: options.createBackup ?? true,
            repo_path: options.repoPath ?? null,
          },
          signal,
        }),
      );
    },

    listWorktreePrs: (
      wid: string,
      refresh = false,
      signal?: AbortSignal,
    ): Promise<PrListResult> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{wid}/prs', {
          params: { path: { wid }, query: { refresh } },
          signal,
        }),
      );
    },

    listCodeComments: (
      query: {
        session_id?: string;
        worktree_id?: string;
        status?: 'open' | 'sent' | 'resolved';
        cursor?: string | null;
        limit?: number;
      } = {},
      signal?: AbortSignal,
    ): Promise<CodeCommentListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/code-comments', {
          params: { query },
          signal,
        }),
      );
    },

    createCodeComment: (
      body: CreateCodeCommentInput,
      signal?: AbortSignal,
    ): Promise<CodeComment> => {
      return transport.unwrap(
        transport.client.POST('/v1/code-comments', { body, signal }),
      );
    },

    updateCodeComment: (
      commentId: string,
      body: UpdateCodeCommentInput,
      signal?: AbortSignal,
    ): Promise<CodeComment> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/code-comments/{comment_id}', {
          params: { path: { comment_id: commentId } },
          body,
          signal,
        }),
      );
    },

    deleteCodeComment: (
      commentId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/code-comments/{comment_id}', {
          params: { path: { comment_id: commentId } },
          signal,
        }),
      );
    },

    batchSendCodeComments: (
      body: BatchSendCodeCommentsInput,
      signal?: AbortSignal,
    ): Promise<BatchSendCodeCommentsResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/code-comments/batch-send', { body, signal }),
      );
    },
  };
}

export type WorkspaceApi = ReturnType<typeof createWorkspaceApi>;
