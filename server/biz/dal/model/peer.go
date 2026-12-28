package model

// PairedServer represents a row in the paired_servers federation table.
// Inbound tokens are stored solely as SHA-256 hashes; outbound tokens are
// persisted as AES-256-GCM ciphertexts protected by the server master key.
type PairedServer struct {
	ID                  string  `gorm:"column:id;primaryKey"`
	ServerID            string  `gorm:"column:server_id;not null;uniqueIndex:uq_paired_servers_server_id"`
	Name                string  `gorm:"column:name;not null"`
	PublicKey           string  `gorm:"column:public_key;not null"`
	Fingerprint         string  `gorm:"column:fingerprint;not null"`
	Endpoint            *string `gorm:"column:endpoint"`
	TransportHint       string  `gorm:"column:transport_hint;not null;default:'direct'"`
	InboundTokenHash    string  `gorm:"column:inbound_token_hash;not null"`
	OutboundTokenCipher string  `gorm:"column:outbound_token_cipher;not null;default:''"`
	TrustRevision       int64   `gorm:"column:trust_revision;not null;default:1"`
	CapabilitiesJSON    string  `gorm:"column:capabilities_json;not null;default:'[]'"`
	CachedBotsJSON      string  `gorm:"column:cached_bots_json;not null;default:'[]'"`
	CachedBotsAt        *string `gorm:"column:cached_bots_at"`
	TailscaleNode       *string `gorm:"column:tailscale_node"`
	LastSeenAt          *string `gorm:"column:last_seen_at"`
	DisconnectedAt      *string `gorm:"column:disconnected_at"`
	RevokedAt           *string `gorm:"column:revoked_at"`
	CreatedAt           string  `gorm:"column:created_at;not null"`
	UpdatedAt           string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQL table name for PairedServer.
func (PairedServer) TableName() string {
	return "paired_servers"
}

// PeerOutbox represents a durable cross-peer delivery envelope written in the
// same WriteTx as business state, supporting coalesce_key progress compression
// and per-conversation held_reason poison-message isolation.
type PeerOutbox struct {
	ID              string  `gorm:"column:id;primaryKey"`
	PeerID          string  `gorm:"column:peer_id;not null"`
	ConversationKey string  `gorm:"column:conversation_key;not null;default:''"`
	CoalesceKey     *string `gorm:"column:coalesce_key"`
	RequestID       string  `gorm:"column:request_id;not null"`
	Method          string  `gorm:"column:method;not null"`
	PayloadJSON     string  `gorm:"column:payload_json;not null"`
	Status          string  `gorm:"column:status;not null;default:'pending'"`
	HeldReason      *string `gorm:"column:held_reason"`
	Attempts        int64   `gorm:"column:attempts;not null;default:0"`
	LastError       *string `gorm:"column:last_error"`
	NextRetryAt     *string `gorm:"column:next_retry_at"`
	ExpiresAt       string  `gorm:"column:expires_at;not null"`
	CreatedAt       string  `gorm:"column:created_at;not null"`
	UpdatedAt       string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQL table name for PeerOutbox.
func (PeerOutbox) TableName() string {
	return "peer_outbox"
}

// PeerMutationReceipt records idempotent outcomes of mutating inbound peer RPCs
// keyed by (caller_server_id, request_id) and payload_hash.
type PeerMutationReceipt struct {
	CallerServerID string `gorm:"column:caller_server_id;primaryKey;not null"`
	RequestID      string `gorm:"column:request_id;primaryKey;not null"`
	Method         string `gorm:"column:method;not null"`
	PayloadHash    string `gorm:"column:payload_hash;not null"`
	StatusCode     int64  `gorm:"column:status_code;not null"`
	ResponseJSON   string `gorm:"column:response_json;not null"`
	CreatedAt      string `gorm:"column:created_at;not null"`
	ExpiresAt      string `gorm:"column:expires_at;not null"`
}

// TableName returns the SQL table name for PeerMutationReceipt.
func (PeerMutationReceipt) TableName() string {
	return "peer_mutation_receipts"
}

// PeerLink tracks cross-peer mail and delegation correlations, 1-hop loop
// guards, offline stop_owed recovery flags, and lid-sleep reconnect deadlines.
type PeerLink struct {
	ID                  string  `gorm:"column:id;primaryKey"`
	PeerID              string  `gorm:"column:peer_id;not null"`
	PeerServerID        string  `gorm:"column:peer_server_id;not null"`
	Direction           string  `gorm:"column:direction;not null"`
	Kind                string  `gorm:"column:kind;not null"`
	OriginHop           int64   `gorm:"column:origin_hop;not null;default:0"`
	ConversationKey     string  `gorm:"column:conversation_key;not null;default:''"`
	LocalRefID          string  `gorm:"column:local_ref_id;not null;default:''"`
	RemoteRefID         string  `gorm:"column:remote_ref_id;not null;default:''"`
	LocalDispatchID     *string `gorm:"column:local_dispatch_id"`
	RemoteDispatchID    *string `gorm:"column:remote_dispatch_id"`
	LocalBotID          *string `gorm:"column:local_bot_id"`
	LocalSessionID      *string `gorm:"column:local_session_id"`
	RemoteBotRef        string  `gorm:"column:remote_bot_ref;not null;default:''"`
	WorkItemID          *string `gorm:"column:work_item_id"`
	InboxItemID         *string `gorm:"column:inbox_item_id"`
	State               string  `gorm:"column:state;not null;default:'running'"`
	Freshness           string  `gorm:"column:freshness;not null;default:'live'"`
	StopOwed            int64   `gorm:"column:stop_owed;not null;default:0"`
	ReconnectDeadlineAt *string `gorm:"column:reconnect_deadline_at"`
	PayloadJSON         string  `gorm:"column:payload_json;not null;default:'{}'"`
	ResultJSON          *string `gorm:"column:result_json"`
	ErrorCode           *string `gorm:"column:error_code"`
	ErrorMessage        *string `gorm:"column:error_message"`
	LastSyncedAt        *string `gorm:"column:last_synced_at"`
	CreatedAt           string  `gorm:"column:created_at;not null"`
	UpdatedAt           string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQL table name for PeerLink.
func (PeerLink) TableName() string {
	return "peer_links"
}

// PeerAllowance stores inbound authorization policy (always_allow, ask, deny)
// keyed by (peer_fingerprint, local_bot_id) where "*" denotes all local Bots.
type PeerAllowance struct {
	ID              string `gorm:"column:id;primaryKey"`
	PeerFingerprint string `gorm:"column:peer_fingerprint;not null"`
	LocalBotID      string `gorm:"column:local_bot_id;not null;default:'*'"`
	Policy          string `gorm:"column:policy;not null"`
	CreatedAt       string `gorm:"column:created_at;not null"`
	UpdatedAt       string `gorm:"column:updated_at;not null"`
}

// TableName returns the SQL table name for PeerAllowance.
func (PeerAllowance) TableName() string {
	return "peer_allowances"
}
