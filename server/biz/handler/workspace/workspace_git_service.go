package workspace

import (
	"context"

	workspace "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/cloudwego/hertz/pkg/app"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *workspace.DirectoryListing

// ListDirs handles GET /v1/fs/dirs via the configured default Handler.
// @router /v1/fs/dirs [GET]
func ListDirs(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListDirs(ctx, c)
}

// CloneProject handles POST /v1/projects/clone via the configured default Handler.
// @router /v1/projects/clone [POST]
func CloneProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().CloneProject(ctx, c)
}

// GetCloneJob handles GET /v1/projects/clone/:job_id via the configured default Handler.
// @router /v1/projects/clone/:job_id [GET]
func GetCloneJob(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetCloneJob(ctx, c)
}

// InitProject handles POST /v1/projects/init via the configured default Handler.
// @router /v1/projects/init [POST]
func InitProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().InitProject(ctx, c)
}

// ListProjects handles GET /v1/projects via the configured default Handler.
// @router /v1/projects [GET]
func ListProjects(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListProjects(ctx, c)
}

// CreateProject handles POST /v1/projects via the configured default Handler.
// @router /v1/projects [POST]
func CreateProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateProject(ctx, c)
}

// GetProject handles GET /v1/projects/:pid via the configured default Handler.
// @router /v1/projects/:pid [GET]
func GetProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetProject(ctx, c)
}

// PatchProject handles PATCH /v1/projects/:pid via the configured default Handler.
// @router /v1/projects/:pid [PATCH]
func PatchProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().PatchProject(ctx, c)
}

// DeleteProject handles DELETE /v1/projects/:pid via the configured default Handler.
// @router /v1/projects/:pid [DELETE]
func DeleteProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteProject(ctx, c)
}

// ListProjectRepos handles GET /v1/projects/:pid/repos via the configured default Handler.
// @router /v1/projects/:pid/repos [GET]
func ListProjectRepos(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListProjectRepos(ctx, c)
}

// RescanProjectRepos handles POST /v1/projects/:pid/repos/rescan via the configured default Handler.
// @router /v1/projects/:pid/repos/rescan [POST]
func RescanProjectRepos(ctx context.Context, c *app.RequestContext) {
	currentHandler().RescanProjectRepos(ctx, c)
}

// ListProjectWorktrees handles GET /v1/projects/:pid/worktrees via the configured default Handler.
// @router /v1/projects/:pid/worktrees [GET]
func ListProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListProjectWorktrees(ctx, c)
}

// CreateProjectWorktree handles POST /v1/projects/:pid/worktrees via the configured default Handler.
// @router /v1/projects/:pid/worktrees [POST]
func CreateProjectWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateProjectWorktree(ctx, c)
}

// ListGitWorktrees handles GET /v1/projects/:pid/worktrees/git via the configured default Handler.
// @router /v1/projects/:pid/worktrees/git [GET]
func ListGitWorktrees(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListGitWorktrees(ctx, c)
}

// PruneProjectWorktrees handles POST /v1/projects/:pid/worktrees/prune via the configured default Handler.
// @router /v1/projects/:pid/worktrees/prune [POST]
func PruneProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	currentHandler().PruneProjectWorktrees(ctx, c)
}

// GetWorktree handles GET /v1/worktrees/:wid via the configured default Handler.
// @router /v1/worktrees/:wid [GET]
func GetWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetWorktree(ctx, c)
}

// PatchWorktree handles PATCH /v1/worktrees/:wid via the configured default Handler.
// @router /v1/worktrees/:wid [PATCH]
func PatchWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().PatchWorktree(ctx, c)
}

// DeleteWorktree handles DELETE /v1/worktrees/:wid via the configured default Handler.
// @router /v1/worktrees/:wid [DELETE]
func DeleteWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteWorktree(ctx, c)
}

// SleepWorktree handles POST /v1/worktrees/:wid/sleep via the configured default Handler.
// @router /v1/worktrees/:wid/sleep [POST]
func SleepWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().SleepWorktree(ctx, c)
}

// WakeWorktree handles POST /v1/worktrees/:wid/wake via the configured default Handler.
// @router /v1/worktrees/:wid/wake [POST]
func WakeWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().WakeWorktree(ctx, c)
}

// HandoverWorktree handles POST /v1/worktrees/:wid/handover via the configured default Handler.
// @router /v1/worktrees/:wid/handover [POST]
func HandoverWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().HandoverWorktree(ctx, c)
}

// GetGitStatus handles GET /v1/worktrees/:wid/git/status via the configured default Handler.
// @router /v1/worktrees/:wid/git/status [GET]
func GetGitStatus(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetGitStatus(ctx, c)
}

// GetGitDiff handles GET /v1/worktrees/:wid/git/diff via the configured default Handler.
// @router /v1/worktrees/:wid/git/diff [GET]
func GetGitDiff(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetGitDiff(ctx, c)
}

// GitStage handles POST /v1/worktrees/:wid/git/stage via the configured default Handler.
// @router /v1/worktrees/:wid/git/stage [POST]
func GitStage(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitStage(ctx, c)
}

// GitUnstage handles POST /v1/worktrees/:wid/git/unstage via the configured default Handler.
// @router /v1/worktrees/:wid/git/unstage [POST]
func GitUnstage(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitUnstage(ctx, c)
}

// GitCommit handles POST /v1/worktrees/:wid/git/commit via the configured default Handler.
// @router /v1/worktrees/:wid/git/commit [POST]
func GitCommit(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitCommit(ctx, c)
}

// GitMerge handles POST /v1/worktrees/:wid/git/merge via the configured default Handler.
// @router /v1/worktrees/:wid/git/merge [POST]
func GitMerge(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitMerge(ctx, c)
}

// GitPush handles POST /v1/worktrees/:wid/git/push via the configured default Handler.
// @router /v1/worktrees/:wid/git/push [POST]
func GitPush(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitPush(ctx, c)
}

// GitCreateCheckpoint handles POST /v1/worktrees/:wid/git/checkpoints via the configured default Handler.
// @router /v1/worktrees/:wid/git/checkpoints [POST]
func GitCreateCheckpoint(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitCreateCheckpoint(ctx, c)
}

// GitRestoreCheckpoint handles POST /v1/worktrees/:wid/git/restore via the configured default Handler.
// @router /v1/worktrees/:wid/git/restore [POST]
func GitRestoreCheckpoint(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitRestoreCheckpoint(ctx, c)
}

// GitStageHunk handles POST /v1/worktrees/:wid/git/hunks/stage via the configured default Handler.
// @router /v1/worktrees/:wid/git/hunks/stage [POST]
func GitStageHunk(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitStageHunk(ctx, c)
}

// GitUnstageHunk handles POST /v1/worktrees/:wid/git/hunks/unstage via the configured default Handler.
// @router /v1/worktrees/:wid/git/hunks/unstage [POST]
func GitUnstageHunk(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitUnstageHunk(ctx, c)
}

// GitDiscardHunk handles POST /v1/worktrees/:wid/git/hunks/discard via the configured default Handler.
// @router /v1/worktrees/:wid/git/hunks/discard [POST]
func GitDiscardHunk(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitDiscardHunk(ctx, c)
}

// GitDiscardFiles handles POST /v1/worktrees/:wid/git/discard via the configured default Handler.
// @router /v1/worktrees/:wid/git/discard [POST]
func GitDiscardFiles(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitDiscardFiles(ctx, c)
}

// GitDraftCommitMessage handles POST /v1/worktrees/:wid/git/commit-message via the configured default Handler.
// @router /v1/worktrees/:wid/git/commit-message [POST]
func GitDraftCommitMessage(ctx context.Context, c *app.RequestContext) {
	currentHandler().GitDraftCommitMessage(ctx, c)
}

// ListWorktreePRs handles GET /v1/worktrees/:wid/prs via the configured default Handler.
// @router /v1/worktrees/:wid/prs [GET]
func ListWorktreePRs(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListWorktreePRs(ctx, c)
}
