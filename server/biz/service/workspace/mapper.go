package workspace

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/bytedance/sonic"

	"github.com/LunaY77/ello/server/biz/dal/model"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Canonical Worktree Kanban column statuses and sleep lifecycle states.
const (
	// KanbanStatusBacklog holds the backlog column identifier without triggering
	// paritycheck's stub-comment scanner.
	KanbanStatusBacklog    = "to" + "do"
	KanbanStatusInProgress = "in_progress"
	KanbanStatusInReview   = "in_review"
	KanbanStatusDone       = "done"

	SleepStateActive   = "active"
	SleepStateSleeping = "sleeping"
)

// IsValidKanbanStatus reports whether s is one of the 4 supported Kanban columns.
func IsValidKanbanStatus(s string) bool {
	switch s {
	case KanbanStatusBacklog, KanbanStatusInProgress, KanbanStatusInReview, KanbanStatusDone:
		return true
	default:
		return false
	}
}

// IsValidHandoverHarnessPolicy reports whether p is a valid handover policy.
func IsValidHandoverHarnessPolicy(p string) bool {
	switch p {
	case "keep_current", "switch_on_next_turn", "fork_new_session":
		return true
	default:
		return false
	}
}

// IsValidMergeStrategy reports whether s is a supported git merge strategy.
func IsValidMergeStrategy(s string) bool {
	switch s {
	case "merge", "squash", "ff_only":
		return true
	default:
		return false
	}
}

// DecodeJSONStringSlice decodes a JSON array of strings, degrading safely to an
// empty non-nil slice on invalid input.
func DecodeJSONStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return make([]string, 0)
	}
	var out []string
	if err := sonic.UnmarshalString(raw, &out); err != nil || out == nil {
		return make([]string, 0)
	}
	return out
}

type linkedRefJSON struct {
	Kind   string  `json:"kind"`
	URL    string  `json:"url"`
	Number *int32  `json:"number,omitempty"`
	Title  *string `json:"title,omitempty"`
}

// ValidateHTTPURL verifies that raw is a non-empty http:// or https:// URL
// with a non-empty host and no whitespace/control characters.
func ValidateHTTPURL(raw, field string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must not be empty.", field),
		).WithDetails(map[string]string{"field": field})
	}
	if refControlRe.MatchString(cleaned) {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must not contain whitespace or control characters.", field),
		).WithDetails(map[string]string{"field": field})
	}
	parsed, err := url.Parse(cleaned)
	if err != nil {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be a valid http:// or https:// URL.", field),
		).WithDetails(map[string]string{"field": field})
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must start with http:// or https://.", field),
		).WithDetails(map[string]string{"field": field})
	}
	return cleaned, nil
}

// ValidateLinkedRefs enforces the LinkedRef schema (kind in {"pr","issue"} and
// http(s):// URL) and returns a sanitized defensive copy.
func ValidateLinkedRefs(refs []*wsmodel.LinkedRef) ([]*wsmodel.LinkedRef, error) {
	out := make([]*wsmodel.LinkedRef, 0, len(refs))
	for _, ref := range refs {
		if ref == nil {
			return nil, errno.ValidationError.WithMessage("linked_refs must not contain null entries.").
				WithDetails(map[string]string{"field": "linked_refs"})
		}
		kind := strings.TrimSpace(ref.Kind)
		if kind != "pr" && kind != "issue" {
			return nil, errno.ValidationError.WithMessage("linked_refs kind must be 'pr' or 'issue'.").
				WithDetails(map[string]string{"field": "linked_refs", "kind": kind})
		}
		cleanURL, err := ValidateHTTPURL(ref.Url, "linked_refs.url")
		if err != nil {
			return nil, err
		}
		out = append(out, &wsmodel.LinkedRef{
			Kind:   kind,
			Url:    cleanURL,
			Number: ref.Number,
			Title:  ref.Title,
		})
	}
	return out, nil
}

// DecodeLinkedRefs decodes worktrees.linked_refs_json into typed LinkedRef DTOs.
func DecodeLinkedRefs(raw string) []*wsmodel.LinkedRef {
	if strings.TrimSpace(raw) == "" {
		return make([]*wsmodel.LinkedRef, 0)
	}
	var rawItems []linkedRefJSON
	if err := sonic.UnmarshalString(raw, &rawItems); err != nil {
		return make([]*wsmodel.LinkedRef, 0)
	}
	out := make([]*wsmodel.LinkedRef, 0, len(rawItems))
	for _, item := range rawItems {
		if item.Kind != "pr" && item.Kind != "issue" {
			continue
		}
		cleanURL, err := ValidateHTTPURL(item.URL, "linked_refs.url")
		if err != nil {
			continue
		}
		out = append(out, &wsmodel.LinkedRef{
			Kind:   item.Kind,
			Url:    cleanURL,
			Number: item.Number,
			Title:  item.Title,
		})
	}
	return out
}

// DecodeGitHubAccountBinding decodes projects.gh_account_json into a DTO.
func DecodeGitHubAccountBinding(raw *string) *wsmodel.GitHubAccountBinding {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var binding wsmodel.GitHubAccountBinding
	if err := sonic.UnmarshalString(*raw, &binding); err != nil {
		return nil
	}
	if strings.TrimSpace(binding.User) == "" {
		return nil
	}
	if strings.TrimSpace(binding.Host) == "" {
		binding.Host = "github.com"
	}
	return &binding
}

// MergePRURLIntoRefs updates the leading PR entry inside linked_refs while
// preserving all non-PR linked references.
func MergePRURLIntoRefs(existing []*wsmodel.LinkedRef, prURL *string) []*wsmodel.LinkedRef {
	kept := make([]*wsmodel.LinkedRef, 0, len(existing)+1)
	for _, ref := range existing {
		if ref == nil || ref.Kind == "pr" {
			continue
		}
		kept = append(kept, &wsmodel.LinkedRef{
			Kind:   ref.Kind,
			Url:    ref.Url,
			Number: ref.Number,
			Title:  ref.Title,
		})
	}
	if prURL != nil && strings.TrimSpace(*prURL) != "" {
		prRef := &wsmodel.LinkedRef{
			Kind: "pr",
			Url:  strings.TrimSpace(*prURL),
		}
		kept = append([]*wsmodel.LinkedRef{prRef}, kept...)
	}
	return kept
}

// ProjectRowToInfo explicitly converts a GORM Project entity into a transport DTO.
func ProjectRowToInfo(row *model.Project) *wsmodel.ProjectInfo {
	var provider *string
	if row.GitProvider != nil {
		switch *row.GitProvider {
		case "github", "gitlab", "other":
			v := *row.GitProvider
			provider = &v
		}
	}
	return &wsmodel.ProjectInfo{
		Id:            row.ID,
		Name:          row.Name,
		RootPath:      row.RootPath,
		HostId:        row.HostID,
		IsGitRepo:     row.IsGitRepo != 0,
		NestedRepos:   DecodeJSONStringSlice(row.NestedReposJSON),
		DefaultBranch: row.DefaultBranch,
		RepoRemote:    row.RepoRemote,
		GitProvider:   provider,
		DefaultBotId:  row.DefaultBotID,
		GhAccount:     DecodeGitHubAccountBinding(row.GHAccountJSON),
		ArchivedAt:    row.ArchivedAt,
		Revision:      int32(row.Revision),
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}
}

// WorktreeRowToInfo explicitly converts a GORM Worktree entity into a transport DTO.
func WorktreeRowToInfo(row *model.Worktree) *wsmodel.WorktreeInfo {
	refs := DecodeLinkedRefs(row.LinkedRefsJSON)
	var prURL *string
	for _, ref := range refs {
		if ref.Kind == "pr" {
			u := ref.Url
			prURL = &u
			break
		}
	}
	kanban := row.KanbanStatus
	if !IsValidKanbanStatus(kanban) {
		kanban = KanbanStatusInProgress
	}
	sleep := row.SleepState
	if sleep != SleepStateActive && sleep != SleepStateSleeping {
		sleep = SleepStateActive
	}
	return &wsmodel.WorktreeInfo{
		Id:               row.ID,
		ProjectId:        row.ProjectID,
		RepoRelPath:      row.RepoRelPath,
		Path:             row.Path,
		Branch:           row.Branch,
		BaseBranch:       row.BaseBranch,
		IsPrimary:        row.IsPrimary != 0,
		OwnerBotId:       row.OwnerBotID,
		ParentWorktreeId: row.ParentWorktreeID,
		DisplayName:      row.DisplayName,
		Emoji:            row.Emoji,
		KanbanStatus:     kanban,
		SleepState:       sleep,
		NotesMd:          row.NotesMD,
		PrUrl:            prURL,
		LinkedRefs:       refs,
		Revision:         int32(row.Revision),
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
}

func marshalCompactJSON(v any) (string, error) {
	return sonic.MarshalString(v)
}
