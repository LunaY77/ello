import { createIdempotencyKey, type ApiTransport } from '../transport';
import type {
  CloneJob,
  DirectoryListing,
  ListeningPortListResponse,
  MemoryRebuildResponse,
  MemoryTopicDetail,
  Project,
  ProjectCloneRequest,
  ProjectCreateRequest,
  ProjectInitRequest,
  ProjectInitResponse,
  ProjectListResponse,
  ProjectMemoryList,
  ProjectMemoryTopicArchiveRequest,
  ProjectMemoryTopicPatchRequest,
  ProjectMemoryTopicPutRequest,
  ProjectPatchRequest,
  ProjectReposResponse,
  Worktree,
  WorktreeCreateRequest,
  WorktreeCreateResponse,
  WorktreeHandoverRequest,
  WorktreeHandoverResult,
  WorktreeListResponse,
  WorktreePatchRequest,
} from '../types';

/**
 * 本地目录浏览、Projects 仓库管理与 Worktrees 生命周期接口。
 */
export function createProjectsApi(transport: ApiTransport) {
  return {
    listDirs: (
      path?: string,
      signal?: AbortSignal,
    ): Promise<DirectoryListing> => {
      return transport.unwrap(
        transport.client.GET('/v1/fs/dirs', {
          params: { query: path ? { path } : {} },
          signal,
        }),
      );
    },

    listProjects: (
      query: {
        include_archived?: boolean;
        cursor?: string | null;
        limit?: number;
      } = {},
      signal?: AbortSignal,
    ): Promise<ProjectListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects', { params: { query }, signal }),
      );
    },

    createProject: (
      body: ProjectCreateRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<Project> => {
      return transport.unwrap(
        transport.client.POST('/v1/projects', {
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    getProject: (pid: string, signal?: AbortSignal): Promise<Project> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects/{pid}', {
          params: { path: { pid } },
          signal,
        }),
      );
    },

    updateProject: (
      pid: string,
      body: ProjectPatchRequest,
      signal?: AbortSignal,
    ): Promise<Project> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/projects/{pid}', {
          params: { path: { pid } },
          body,
          signal,
        }),
      );
    },

    deleteProject: (pid: string, signal?: AbortSignal): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/projects/{pid}', {
          params: { path: { pid } },
          signal,
        }),
      );
    },

    listProjectRepos: (
      pid: string,
      signal?: AbortSignal,
    ): Promise<ProjectReposResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects/{pid}/repos', {
          params: { path: { pid } },
          signal,
        }),
      );
    },

    rescanProjectRepos: (
      pid: string,
      signal?: AbortSignal,
    ): Promise<ProjectReposResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/projects/{pid}/repos/rescan', {
          params: { path: { pid } },
          signal,
        }),
      );
    },

    cloneProject: (
      body: ProjectCloneRequest,
      signal?: AbortSignal,
    ): Promise<CloneJob> => {
      return transport.unwrap(
        transport.client.POST('/v1/projects/clone', { body, signal }),
      );
    },

    getCloneJob: (jobId: string, signal?: AbortSignal): Promise<CloneJob> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects/clone/{job_id}', {
          params: { path: { job_id: jobId } },
          signal,
        }),
      );
    },

    initProject: (
      body: ProjectInitRequest,
      signal?: AbortSignal,
    ): Promise<ProjectInitResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/projects/init', { body, signal }),
      );
    },

    listWorktrees: (
      pid: string,
      query: { cursor?: string | null; limit?: number } = {},
      signal?: AbortSignal,
    ): Promise<WorktreeListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects/{pid}/worktrees', {
          params: { path: { pid }, query },
          signal,
        }),
      );
    },

    createWorktree: (
      pid: string,
      body: WorktreeCreateRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<WorktreeCreateResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/projects/{pid}/worktrees', {
          params: { path: { pid } },
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    getWorktree: (wid: string, signal?: AbortSignal): Promise<Worktree> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{wid}', {
          params: { path: { wid } },
          signal,
        }),
      );
    },

    updateWorktree: (
      wid: string,
      body: WorktreePatchRequest,
      signal?: AbortSignal,
    ): Promise<Worktree> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/worktrees/{wid}', {
          params: { path: { wid } },
          body,
          signal,
        }),
      );
    },

    deleteWorktree: (
      wid: string,
      options: { force?: boolean } = {},
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/worktrees/{wid}', {
          params: { path: { wid }, query: options },
          signal,
        }),
      );
    },

    sleepWorktree: (
      wid: string,
      expectedRevision?: number,
      signal?: AbortSignal,
    ): Promise<Worktree> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/sleep', {
          params: { path: { wid } },
          body:
            expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : undefined,
          signal,
        }),
      );
    },

    wakeWorktree: (
      wid: string,
      expectedRevision?: number,
      signal?: AbortSignal,
    ): Promise<Worktree> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/wake', {
          params: { path: { wid } },
          body:
            expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : undefined,
          signal,
        }),
      );
    },

    handoverWorktree: (
      wid: string,
      body: WorktreeHandoverRequest,
      signal?: AbortSignal,
      idempotencyKey = createIdempotencyKey(),
    ): Promise<WorktreeHandoverResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/handover', {
          params: { path: { wid } },
          body,
          headers: { 'Idempotency-Key': idempotencyKey },
          signal,
        }),
      );
    },

    listWorktreePorts: (
      wid: string,
      refresh = false,
      signal?: AbortSignal,
    ): Promise<ListeningPortListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{wid}/ports', {
          params: { path: { wid }, query: { refresh } },
          signal,
        }),
      );
    },

    listProjectMemory: (
      projectId: string,
      query: {
        cursor?: string | null;
        limit?: number;
        include_archived?: boolean;
      } = {},
      signal?: AbortSignal,
    ): Promise<ProjectMemoryList> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects/{project_id}/memory', {
          params: { path: { project_id: projectId }, query },
          signal,
        }),
      );
    },

    getProjectMemoryTopic: (
      projectId: string,
      topic: string,
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.GET('/v1/projects/{project_id}/memory/{topic}', {
          params: { path: { project_id: projectId, topic } },
          signal,
        }),
      );
    },

    putProjectMemoryTopic: (
      projectId: string,
      topic: string,
      body: ProjectMemoryTopicPutRequest,
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.PUT('/v1/projects/{project_id}/memory/{topic}', {
          params: { path: { project_id: projectId, topic } },
          body,
          signal,
        }),
      );
    },

    patchProjectMemoryTopic: (
      projectId: string,
      topic: string,
      body: ProjectMemoryTopicPatchRequest,
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.POST(
          '/v1/projects/{project_id}/memory/{topic}/patch',
          {
            params: { path: { project_id: projectId, topic } },
            body,
            signal,
          },
        ),
      );
    },

    archiveProjectMemoryTopic: (
      projectId: string,
      topic: string,
      body: ProjectMemoryTopicArchiveRequest = {},
      signal?: AbortSignal,
    ): Promise<MemoryTopicDetail> => {
      return transport.unwrap(
        transport.client.POST(
          '/v1/projects/{project_id}/memory/{topic}/archive',
          {
            params: { path: { project_id: projectId, topic } },
            body,
            signal,
          },
        ),
      );
    },

    deleteProjectMemoryTopic: (
      projectId: string,
      topic: string,
      expectedRevision: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/projects/{project_id}/memory/{topic}', {
          params: {
            path: { project_id: projectId, topic },
            query: { expected_revision: expectedRevision },
          },
          signal,
        }),
      );
    },

    rebuildProjectMemory: (
      projectId: string,
      signal?: AbortSignal,
    ): Promise<MemoryRebuildResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/projects/{project_id}/memory/rebuild', {
          params: { path: { project_id: projectId } },
          signal,
        }),
      );
    },
  };
}

export type ProjectsApi = ReturnType<typeof createProjectsApi>;
