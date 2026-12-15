package workspace

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/mw"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// GetWorktree handles GET /v1/worktrees/:wid (HTTP-169).
func (h *Handler) GetWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	resp, err := h.svc.GetWorktree(ctx, c.Param("wid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PatchWorktree handles PATCH /v1/worktrees/:wid (HTTP-170).
func (h *Handler) PatchWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		ExpectedRevision int32                `json:"expected_revision"`
		DisplayName      *string              `json:"display_name"`
		Emoji            *string              `json:"emoji"`
		KanbanStatus     *string              `json:"kanban_status"`
		NotesMD          *string              `json:"notes_md"`
		Notes            *string              `json:"notes"`
		PRURL            *string              `json:"pr_url"`
		LinkedRefs       []*wsmodel.LinkedRef `json:"linked_refs"`
		ParentWorktreeID *string              `json:"parent_worktree_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if _, hasRev := raw["expected_revision"]; !hasRev || body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	_, hasNotesMD := raw["notes_md"]
	_, hasNotes := raw["notes"]
	if hasNotesMD && hasNotes && !equalStrPtr(body.NotesMD, body.Notes) {
		mw.WriteError(c, errno.ValidationError.WithMessage(
			"Provide either 'notes_md' or 'notes', not conflicting values for both.",
		))
		return
	}
	notesVal := body.NotesMD
	if !hasNotesMD && hasNotes {
		notesVal = body.Notes
	}
	prURL, prErr := validateOptionalPRURL(body.PRURL)
	if prErr != nil {
		mw.WriteError(c, prErr)
		return
	}

	_, hasDisplay := raw["display_name"]
	_, hasEmoji := raw["emoji"]
	_, hasKanban := raw["kanban_status"]
	_, hasPRURL := raw["pr_url"]
	_, hasRefs := raw["linked_refs"]
	_, hasParent := raw["parent_worktree_id"]

	var validatedRefs []*wsmodel.LinkedRef
	if hasRefs && body.LinkedRefs != nil {
		var rErr error
		validatedRefs, rErr = wssvc.ValidateLinkedRefs(body.LinkedRefs)
		if rErr != nil {
			mw.WriteError(c, rErr)
			return
		}
	}

	resp, err := h.svc.UpdateWorktree(ctx, c.Param("wid"), wssvc.WorktreePatchInput{
		ExpectedRevision:    body.ExpectedRevision,
		HasDisplayName:      hasDisplay,
		DisplayName:         body.DisplayName,
		HasEmoji:            hasEmoji,
		Emoji:               body.Emoji,
		HasKanbanStatus:     hasKanban && body.KanbanStatus != nil,
		KanbanStatus:        body.KanbanStatus,
		HasNotesMD:          hasNotesMD || hasNotes,
		NotesMD:             notesVal,
		HasPRURL:            hasPRURL,
		PRURL:               prURL,
		HasLinkedRefs:       hasRefs && body.LinkedRefs != nil,
		LinkedRefs:          validatedRefs,
		HasParentWorktreeID: hasParent,
		ParentWorktreeID:    body.ParentWorktreeID,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

func equalStrPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func validateOptionalPRURL(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	cleaned := strings.TrimSpace(*raw)
	if cleaned == "" {
		return nil, nil
	}
	validated, err := wssvc.ValidateHTTPURL(cleaned, "pr_url")
	if err != nil {
		return nil, err
	}
	return &validated, nil
}

// DeleteWorktree handles DELETE /v1/worktrees/:wid (HTTP-168, 204 No Content).
func (h *Handler) DeleteWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	force, err := parseBoolQuery(c, "force", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	deleteBranch, err := parseBoolQuery(c, "delete_branch", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if err := h.svc.DeleteWorktree(ctx, c.Param("wid"), force, deleteBranch); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SleepWorktree handles POST /v1/worktrees/:wid/sleep (HTTP-188).
func (h *Handler) SleepWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		ExpectedRevision *int32 `json:"expected_revision"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if body.ExpectedRevision != nil && *body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := h.svc.SleepWorktree(ctx, c.Param("wid"), body.ExpectedRevision)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// WakeWorktree handles POST /v1/worktrees/:wid/wake (HTTP-191).
func (h *Handler) WakeWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		ExpectedRevision *int32 `json:"expected_revision"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if body.ExpectedRevision != nil && *body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := h.svc.WakeWorktree(ctx, c.Param("wid"), body.ExpectedRevision)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// HandoverWorktree handles POST /v1/worktrees/:wid/handover (HTTP-185).
func (h *Handler) HandoverWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		TargetBotID      string  `json:"target_bot_id"`
		Instruction      *string `json:"instruction"`
		HarnessPolicy    *string `json:"harness_policy"`
		ExpectedRevision *int32  `json:"expected_revision"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.TargetBotID) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("target_bot_id must not be blank."))
		return
	}
	if body.ExpectedRevision != nil && *body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	policy := "keep_current"
	if body.HarnessPolicy != nil {
		policy = *body.HarnessPolicy
	}
	resp, err := h.svc.HandoverWorktree(ctx, c.Param("wid"), body.TargetBotID, body.Instruction, policy, body.ExpectedRevision)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetGitStatus handles GET /v1/worktrees/:wid/git/status (HTTP-183).
func (h *Handler) GetGitStatus(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	resp, err := h.svc.GetStatus(ctx, c.Param("wid"), optionalQueryString(c, "repo_path"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetGitDiff handles GET /v1/worktrees/:wid/git/diff (HTTP-174).
func (h *Handler) GetGitDiff(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	excludeTests, err := parseBoolQuery(c, "exclude_tests", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	includeHunks, err := parseBoolQuery(c, "include_hunks", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	scope := string(c.QueryArgs().Peek("scope"))
	if strings.TrimSpace(scope) == "" {
		scope = "uncommitted"
	}
	resp, err := h.svc.GetDiff(ctx, c.Param("wid"), wssvc.DiffQueryInput{
		Scope:        scope,
		RepoPath:     optionalQueryString(c, "repo_path"),
		BaseRef:      optionalQueryString(c, "base_ref"),
		ExcludeTests: excludeTests,
		Path:         optionalQueryString(c, "path"),
		IncludeHunks: includeHunks,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitStage handles POST /v1/worktrees/:wid/git/stage (HTTP-182).
func (h *Handler) GitStage(ctx context.Context, c *app.RequestContext) {
	h.handleStageOrUnstage(ctx, c, true)
}

// GitUnstage handles POST /v1/worktrees/:wid/git/unstage (HTTP-184).
func (h *Handler) GitUnstage(ctx context.Context, c *app.RequestContext) {
	h.handleStageOrUnstage(ctx, c, false)
}

func (h *Handler) handleStageOrUnstage(ctx context.Context, c *app.RequestContext, stage bool) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Paths    []string `json:"paths"`
		AllFiles bool     `json:"all_files"`
		RepoPath *string  `json:"repo_path"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if !body.AllFiles && len(body.Paths) == 0 {
		mw.WriteError(c, errno.ValidationError.WithMessage("Either 'all_files=true' or non-empty 'paths' is required."))
		return
	}
	var resp *wsmodel.GitStatusResult
	var err error
	if stage {
		resp, err = h.svc.StageFiles(ctx, c.Param("wid"), body.Paths, body.AllFiles, body.RepoPath)
	} else {
		resp, err = h.svc.UnstageFiles(ctx, c.Param("wid"), body.Paths, body.AllFiles, body.RepoPath)
	}
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitCommit handles POST /v1/worktrees/:wid/git/commit (HTTP-172).
func (h *Handler) GitCommit(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Message             string  `json:"message"`
		StripAgentCoauthors *bool   `json:"strip_agent_coauthors"`
		Amend               bool    `json:"amend"`
		AllowEmpty          bool    `json:"allow_empty"`
		RepoPath            *string `json:"repo_path"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.Message) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("Commit message must not be blank."))
		return
	}
	stripCoauthors := true
	if body.StripAgentCoauthors != nil {
		stripCoauthors = *body.StripAgentCoauthors
	}
	resp, err := h.svc.Commit(ctx, c.Param("wid"), wssvc.GitCommitInput{
		Message:             body.Message,
		StripAgentCoauthors: stripCoauthors,
		Amend:               body.Amend,
		AllowEmpty:          body.AllowEmpty,
		RepoPath:            body.RepoPath,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitMerge handles POST /v1/worktrees/:wid/git/merge (HTTP-179).
func (h *Handler) GitMerge(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		SourceBranch        string  `json:"source_branch"`
		Strategy            *string `json:"strategy"`
		Message             *string `json:"message"`
		StripAgentCoauthors *bool   `json:"strip_agent_coauthors"`
		NoFF                bool    `json:"no_ff"`
		RepoPath            *string `json:"repo_path"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.SourceBranch) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("source_branch must not be blank."))
		return
	}
	strategy := "merge"
	if body.Strategy != nil {
		strategy = *body.Strategy
	}
	stripCoauthors := true
	if body.StripAgentCoauthors != nil {
		stripCoauthors = *body.StripAgentCoauthors
	}
	resp, err := h.svc.Merge(ctx, c.Param("wid"), wssvc.GitMergeInput{
		SourceBranch:        strings.TrimSpace(body.SourceBranch),
		Strategy:            strategy,
		Message:             body.Message,
		StripAgentCoauthors: stripCoauthors,
		NoFF:                body.NoFF,
		RepoPath:            body.RepoPath,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitPush handles POST /v1/worktrees/:wid/git/push (HTTP-180).
func (h *Handler) GitPush(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Remote         *string `json:"remote"`
		Branch         *string `json:"branch"`
		SetUpstream    bool    `json:"set_upstream"`
		ForceWithLease bool    `json:"force_with_lease"`
		RepoPath       *string `json:"repo_path"`
	}
	raw, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	remote := "origin"
	if _, hasRemote := raw["remote"]; hasRemote {
		if body.Remote == nil || strings.TrimSpace(*body.Remote) == "" {
			mw.WriteError(c, errno.ValidationError.WithMessage("remote must not be blank."))
			return
		}
		remote = strings.TrimSpace(*body.Remote)
	}
	resp, err := h.svc.Push(ctx, c.Param("wid"), wssvc.GitPushInput{
		Remote:         remote,
		Branch:         body.Branch,
		SetUpstream:    body.SetUpstream,
		ForceWithLease: body.ForceWithLease,
		RepoPath:       body.RepoPath,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitCreateCheckpoint handles POST /v1/worktrees/:wid/git/checkpoints (HTTP-171, 201 Created).
func (h *Handler) GitCreateCheckpoint(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Message  *string `json:"message"`
		RepoPath *string `json:"repo_path"`
	}
	raw, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	message := "ello-checkpoint"
	if _, hasMsg := raw["message"]; hasMsg {
		if body.Message == nil || strings.TrimSpace(*body.Message) == "" {
			mw.WriteError(c, errno.ValidationError.WithMessage("message must not be blank."))
			return
		}
		message = *body.Message
	}
	resp, err := h.svc.CreateCheckpoint(ctx, c.Param("wid"), message, body.RepoPath)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// GitRestoreCheckpoint handles POST /v1/worktrees/:wid/git/restore (HTTP-181).
func (h *Handler) GitRestoreCheckpoint(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		CheckpointRef  string  `json:"checkpoint_ref"`
		CreateBackup   *bool   `json:"create_backup"`
		CleanUntracked bool    `json:"clean_untracked"`
		RepoPath       *string `json:"repo_path"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.CheckpointRef) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("checkpoint_ref must not be blank."))
		return
	}
	createBackup := true
	if body.CreateBackup != nil {
		createBackup = *body.CreateBackup
	}
	resp, err := h.svc.RestoreCheckpoint(
		ctx, c.Param("wid"), strings.TrimSpace(body.CheckpointRef), createBackup, body.CleanUntracked, body.RepoPath,
	)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitStageHunk handles POST /v1/worktrees/:wid/git/hunks/stage (HTTP-177).
func (h *Handler) GitStageHunk(ctx context.Context, c *app.RequestContext) {
	h.handleHunkPatch(ctx, c, "stage")
}

// GitUnstageHunk handles POST /v1/worktrees/:wid/git/hunks/unstage (HTTP-178).
func (h *Handler) GitUnstageHunk(ctx context.Context, c *app.RequestContext) {
	h.handleHunkPatch(ctx, c, "unstage")
}

// GitDiscardHunk handles POST /v1/worktrees/:wid/git/hunks/discard (HTTP-176).
func (h *Handler) GitDiscardHunk(ctx context.Context, c *app.RequestContext) {
	h.handleHunkPatch(ctx, c, "discard")
}

func (h *Handler) handleHunkPatch(ctx context.Context, c *app.RequestContext, op string) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Patch    string  `json:"patch"`
		RepoPath *string `json:"repo_path"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if body.Patch == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("patch must not be empty."))
		return
	}
	var resp any
	var err error
	switch op {
	case "stage":
		resp, err = h.svc.StageHunk(ctx, c.Param("wid"), body.Patch, body.RepoPath)
	case "unstage":
		resp, err = h.svc.UnstageHunk(ctx, c.Param("wid"), body.Patch, body.RepoPath)
	default:
		resp, err = h.svc.DiscardHunk(ctx, c.Param("wid"), body.Patch, body.RepoPath)
	}
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitDiscardFiles handles POST /v1/worktrees/:wid/git/discard (HTTP-175).
func (h *Handler) GitDiscardFiles(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Paths            []string `json:"paths"`
		AllFiles         bool     `json:"all_files"`
		IncludeUntracked bool     `json:"include_untracked"`
		RepoPath         *string  `json:"repo_path"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if !body.AllFiles && len(body.Paths) == 0 {
		mw.WriteError(c, errno.ValidationError.WithMessage("Either 'all_files=true' or non-empty 'paths' is required."))
		return
	}
	resp, err := h.svc.DiscardFiles(ctx, c.Param("wid"), body.Paths, body.AllFiles, body.IncludeUntracked, body.RepoPath)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GitDraftCommitMessage handles POST /v1/worktrees/:wid/git/commit-message (HTTP-173).
func (h *Handler) GitDraftCommitMessage(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Hint     *string `json:"hint"`
		RepoPath *string `json:"repo_path"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.svc.DraftCommitMessage(ctx, c.Param("wid"), body.Hint, body.RepoPath)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ListWorktreePRs handles GET /v1/worktrees/:wid/prs (HTTP-187).
func (h *Handler) ListWorktreePRs(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.prs == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("PR service is not configured."))
		return
	}
	refresh, err := parseBoolQuery(c, "refresh", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.prs.ListPRs(ctx, c.Param("wid"), optionalQueryString(c, "repo_path"), refresh)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
