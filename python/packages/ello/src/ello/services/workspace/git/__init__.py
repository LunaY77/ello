# pyright: strict
"""Git 与 Project/Worktree 控制面子包统一导出。"""

from __future__ import annotations

from ello.services.workspace._subprocess import strip_agent_coauthors
from ello.services.workspace.git.diff import GitDiffOps
from ello.services.workspace.git.models import (
    DEFAULT_SKIP_DIRS,
    EMPTY_TREE_SHA,
    MAX_DIFF_FILE_BYTES,
    DiffFileEntry,
    DiffFileStatus,
    DiffHunk,
    DiffLine,
    GitCheckpointRestoreResult,
    GitCheckpointResult,
    GitCommitResult,
    GitDiffResult,
    GitFileStatus,
    GitMergeResult,
    GitPushResult,
    GitStatusEntry,
    GitStatusResult,
    GitWorktreeListItem,
    HandoverHarnessPolicy,
    LinkedRef,
    MergeStrategy,
    NestedRepoInfo,
    OnWorktreeSleepCallback,
    ProjectInfo,
    WorktreeHandoverResult,
    WorktreeInfo,
)
from ello.services.workspace.git.operations import GitMutationOps
from ello.services.workspace.git.projects import GitProjectOps
from ello.services.workspace.git.runner import GitCommandRunner
from ello.services.workspace.git.service import GitService
from ello.services.workspace.git.status import (
    GitStatusOps,
    _handle_porcelain_v2_entry,
    _parse_porcelain_v2_z,
)
from ello.services.workspace.git.worktree import GitWorktreeOps

__all__ = [
    "DEFAULT_SKIP_DIRS",
    "EMPTY_TREE_SHA",
    "MAX_DIFF_FILE_BYTES",
    "DiffFileEntry",
    "DiffFileStatus",
    "DiffHunk",
    "DiffLine",
    "GitCheckpointRestoreResult",
    "GitCheckpointResult",
    "GitCommandRunner",
    "GitCommitResult",
    "GitDiffOps",
    "GitDiffResult",
    "GitFileStatus",
    "GitMergeResult",
    "GitMutationOps",
    "GitProjectOps",
    "GitPushResult",
    "GitService",
    "GitStatusEntry",
    "GitStatusOps",
    "GitStatusResult",
    "GitWorktreeListItem",
    "GitWorktreeOps",
    "HandoverHarnessPolicy",
    "LinkedRef",
    "MergeStrategy",
    "NestedRepoInfo",
    "OnWorktreeSleepCallback",
    "ProjectInfo",
    "WorktreeHandoverResult",
    "WorktreeInfo",
    "_handle_porcelain_v2_entry",
    "_parse_porcelain_v2_z",
    "strip_agent_coauthors",
]
