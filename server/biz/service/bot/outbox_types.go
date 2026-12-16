package bot

import (
	"bytes"
	"encoding/json"

	"gorm.io/gen/field"
)

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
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

type botCreatedPatch struct {
	Name string `json:"name"`
}

type sessionCreatedPatch struct {
	SessionKind string `json:"session_kind"`
	Title       string `json:"title"`
}

type sessionArchivedPatch struct {
	ArchivedAt string `json:"archived_at"`
}

type sessionBotOfferPatch struct {
	Code    string `json:"code"`
	OfferID string `json:"offer_id"`
	NodeID  string `json:"node_id"`
	Seq     int64  `json:"seq"`
}

type sessionMarkReadPatch struct {
	LastReadSeq int64 `json:"last_read_seq"`
	UnreadCount int   `json:"unread_count"`
}

type runCancelledPatch struct {
	Status  string `json:"status"`
	EndedAt string `json:"ended_at"`
	Reason  string `json:"reason"`
}

type botTogglePatch struct {
	field string
	value bool
}

// MarshalJSON emits a single-key JSON object matching the toggled Bot flag.
func (p botTogglePatch) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	if err := w.writeField(p.field, p.value); err != nil {
		return nil, err
	}
	return w.bytes(), nil
}

type botProjectAccessEntry struct {
	ProjectID  string            `json:"project_id"`
	AccessRole ProjectAccessRole `json:"access_role,omitempty"`
	Granted    bool              `json:"granted"`
}

type botProjectAccessPatch struct {
	ProjectAccess botProjectAccessEntry `json:"project_access"`
}

type botArchivedPatch struct {
	ArchivedAt string `json:"archived_at"`
	Enabled    bool   `json:"enabled"`
	Paused     bool   `json:"paused"`
}

type botDeletedPatch struct {
	Mode            string `json:"mode"`
	ReassignToBotID string `json:"reassign_to_bot_id,omitempty"`
}

type botOrphanArchivedPatch struct {
	OrphanArchived bool   `json:"orphan_archived"`
	ArchivedAt     string `json:"archived_at"`
}

type botSoulPatch struct {
	SoulRevision string `json:"soul_revision"`
	ETag         string `json:"etag"`
}

type botFolderAssignPatch struct {
	FolderID       string `json:"folder_id"`
	FolderPosition int64  `json:"folder_position"`
}

type botFolderReleasePatch struct {
	FolderID       *string `json:"folder_id"`
	FolderPosition int64   `json:"folder_position"`
}

type folderCreatedPatch struct {
	Name     string `json:"name"`
	Position int64  `json:"position"`
}

type folderUpdatePatch struct {
	hasName     bool
	name        string
	hasPosition bool
	position    int64
}

func (p folderUpdatePatch) isEmpty() bool {
	return !p.hasName && !p.hasPosition
}

// MarshalJSON encodes only modified BotFolder fields.
func (p folderUpdatePatch) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	if p.hasName {
		if err := w.writeField("name", p.name); err != nil {
			return nil, err
		}
	}
	if p.hasPosition {
		if err := w.writeField("position", p.position); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
}

type folderPositionPatch struct {
	Position int64 `json:"position"`
}

type folderMarkReadPatch struct {
	MarkedSessionCount int `json:"marked_session_count"`
}

type inboxCreatedPatch struct {
	Kind  InboxKind  `json:"kind"`
	State InboxState `json:"state"`
	Title string     `json:"title"`
}

type inboxStatePatch struct {
	State      InboxState             `json:"state"`
	Outcome    InboxResolutionOutcome `json:"outcome,omitempty"`
	DecidedVia string                 `json:"decided_via,omitempty"`
	Reason     string                 `json:"reason,omitempty"`
}

type memoryTidyPatch struct {
	Status      MemoryTidyStatus `json:"status"`
	SnapshotDir string           `json:"snapshot_dir,omitempty"`
	Scope       UndoScope        `json:"scope,omitempty"`
	UndoneAt    string           `json:"undone_at,omitempty"`
}

type memoryTidyFinishedPatch struct {
	Status          MemoryTidyStatus `json:"status"`
	ChangesCount    int64            `json:"changes_count"`
	SessionsScanned int64            `json:"sessions_scanned"`
}

type memoryUndoPatch struct {
	UndoneTidyRunID string    `json:"undone_tidy_run_id"`
	Scope           UndoScope `json:"scope"`
}

type workItemPatch struct {
	Status     string `json:"status"`
	Title      string `json:"title"`
	OwnerBotID string `json:"owner_bot_id,omitempty"`
}

type workItemNeedsYouPatch struct {
	Status      WorkItemStatus `json:"status"`
	InboxItemID string         `json:"inbox_item_id"`
}

type workItemTouchedPatch struct {
	UpdatedAt string `json:"updated_at"`
}
