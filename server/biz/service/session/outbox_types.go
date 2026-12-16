package session

import (
	"gorm.io/gen/field"
)

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

func nullableBoolInt64Assign(col field.Int64, val *bool) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(boolToInt64(*val))
}

type sessionCreatedPatch struct {
	SessionKind string `json:"session_kind"`
	HarnessID   string `json:"harness_id"`
}

type sessionForkedPatch struct {
	ForkedFromSessionID string `json:"forked_from_session_id"`
	SessionKind         string `json:"session_kind"`
}

type sessionPromotedPatch struct {
	SessionKind string `json:"session_kind"`
	Ephemeral   bool   `json:"ephemeral"`
}

type sessionArchivedPatch struct {
	ArchivedAt string `json:"archived_at"`
}

type sessionHandoverPatch struct {
	BotID                string  `json:"bot_id"`
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type sessionPendingSwitchClearedPatch struct {
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type sessionHarnessSwitchPatch struct {
	HarnessID            string  `json:"harness_id"`
	HarnessRef           *string `json:"harness_ref"`
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type sessionFallbackModelPatch struct {
	ModelOverride   string `json:"model_override"`
	HarnessRefStale bool   `json:"harness_ref_stale"`
}

type sessionCompactionPatch struct {
	ContextTokens     int64  `json:"context_tokens"`
	ContextPrevTokens int64  `json:"context_prev_tokens"`
	CheckpointNodeID  string `json:"checkpoint_node_id"`
}

type sessionRewindPatch struct {
	RewindID        string  `json:"rewind_id"`
	NewHeadNodeID   *string `json:"new_head_node_id"`
	DiskChangesKept bool    `json:"disk_changes_kept"`
}

type sessionRestorePatch struct {
	RestoredRewindID   string `json:"restored_rewind_id"`
	RestoredHeadNodeID string `json:"restored_head_node_id"`
}

type worktreeOwnerPatch struct {
	OwnerBotID string `json:"owner_bot_id"`
}

type runStatusPatch struct {
	Status         string `json:"status"`
	PreviousStatus string `json:"previous_status,omitempty"`
}

type queueItemCreatedPatch struct {
	Status   string `json:"status"`
	Position int64  `json:"position"`
}

type queueItemStatusPatch struct {
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type queueItemPositionPatch struct {
	Position int64 `json:"position"`
}

type queueItemUpdatePatch struct {
	DeliveryMode *string `json:"delivery_mode,omitempty"`
	PayloadJSON  *string `json:"payload_json,omitempty"`
	Status       *string `json:"status,omitempty"`
	UpdatedAt    string  `json:"updated_at"`
}
