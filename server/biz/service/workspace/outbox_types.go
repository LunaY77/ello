package workspace

import (
	"bytes"
	"encoding/json"

	"gorm.io/gen/field"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
)

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

type projectCreatedPatch struct {
	Name             string `json:"name"`
	NestedReposCount int    `json:"nested_repos_count"`
}

type projectRescanPatch struct {
	NestedRepos []string `json:"nested_repos"`
}

type worktreePrimaryCreatedPatch struct {
	Branch    string `json:"branch"`
	IsPrimary bool   `json:"is_primary"`
}

type worktreeCreatedPatch struct {
	Branch      string `json:"branch"`
	RepoRelPath string `json:"repo_rel_path"`
}

type worktreeSleepPatch struct {
	SleepState string `json:"sleep_state"`
}

type worktreeHandoverPatch struct {
	OwnerBotID            string   `json:"owner_bot_id"`
	TransferredSessionIDs []string `json:"transferred_session_ids"`
}

type sessionHandoverPatch struct {
	BotID         string `json:"bot_id"`
	HarnessPolicy string `json:"harness_policy"`
}

type gitOutboxPatch struct {
	Action              string `json:"action"`
	BackupCheckpointRef string `json:"backup_checkpoint_ref,omitempty"`
	CommitSHA           string `json:"commit_sha,omitempty"`
	Branch              string `json:"branch,omitempty"`
	Strategy            string `json:"strategy,omitempty"`
	RestoredRef         string `json:"restored_ref,omitempty"`
}

type projectUpdatePatch struct {
	hasName          bool
	name             string
	hasDefaultBotID  bool
	defaultBotID     *string
	hasDefaultBranch bool
	defaultBranch    *string
	hasGHAccountJSON bool
	ghAccountJSON    *string
}

// MarshalJSON encodes only the explicitly patched project fields, preserving
// explicit null clears while omitting untouched fields.
func (p projectUpdatePatch) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	if p.hasName {
		if err := w.writeField("name", p.name); err != nil {
			return nil, err
		}
	}
	if p.hasDefaultBotID {
		if err := w.writeField("default_bot_id", p.defaultBotID); err != nil {
			return nil, err
		}
	}
	if p.hasDefaultBranch {
		if err := w.writeField("default_branch", p.defaultBranch); err != nil {
			return nil, err
		}
	}
	if p.hasGHAccountJSON {
		if err := w.writeField("gh_account_json", p.ghAccountJSON); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
}

type worktreeUpdatePatch struct {
	hasDisplayName      bool
	displayName         *string
	hasEmoji            bool
	emoji               *string
	hasKanbanStatus     bool
	kanbanStatus        string
	hasNotesMD          bool
	notesMD             string
	hasParentWorktreeID bool
	parentWorktreeID    *string
	hasLinkedRefs       bool
	linkedRefs          []*wsmodel.LinkedRef
}

// MarshalJSON encodes only the explicitly patched worktree fields, preserving
// explicit null clears while omitting untouched fields.
func (p worktreeUpdatePatch) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	if p.hasDisplayName {
		if err := w.writeField("display_name", p.displayName); err != nil {
			return nil, err
		}
	}
	if p.hasEmoji {
		if err := w.writeField("emoji", p.emoji); err != nil {
			return nil, err
		}
	}
	if p.hasKanbanStatus {
		if err := w.writeField("kanban_status", p.kanbanStatus); err != nil {
			return nil, err
		}
	}
	if p.hasNotesMD {
		if err := w.writeField("notes_md", p.notesMD); err != nil {
			return nil, err
		}
	}
	if p.hasParentWorktreeID {
		if err := w.writeField("parent_worktree_id", p.parentWorktreeID); err != nil {
			return nil, err
		}
	}
	if p.hasLinkedRefs {
		if err := w.writeField("linked_refs", p.linkedRefs); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
}

type jsonObjectBuilder struct {
	buf   bytes.Buffer
	count int
}

func newJSONObjectBuilder() *jsonObjectBuilder {
	b := &jsonObjectBuilder{}
	b.buf.WriteByte('{')
	return b
}

func (b *jsonObjectBuilder) writeField(key string, val any) error {
	if b.count > 0 {
		b.buf.WriteByte(',')
	}
	kb, err := json.Marshal(key)
	if err != nil {
		return err
	}
	vb, err := json.Marshal(val)
	if err != nil {
		return err
	}
	b.buf.Write(kb)
	b.buf.WriteByte(':')
	b.buf.Write(vb)
	b.count++
	return nil
}

func (b *jsonObjectBuilder) bytes() []byte {
	b.buf.WriteByte('}')
	return b.buf.Bytes()
}
