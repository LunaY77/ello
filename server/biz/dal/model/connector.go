package model

// Connector represents a row in the connectors table (DB-013).
type Connector struct {
	ID              string  `gorm:"column:id;primaryKey"`
	Kind            string  `gorm:"column:kind;not null"`
	Name            string  `gorm:"column:name;not null"`
	Mark            string  `gorm:"column:mark;not null;default:''"`
	Enabled         int64   `gorm:"column:enabled;not null"`
	TransportMode   *string `gorm:"column:transport_mode"`
	Endpoint        *string `gorm:"column:endpoint"`
	AppID           *string `gorm:"column:app_id"`
	SecretRef       *string `gorm:"column:secret_ref"`
	ConfigJSON      string  `gorm:"column:config_json;not null;default:'{}'"`
	DefaultBotID    *string `gorm:"column:default_bot_id"`
	ConnectionState string  `gorm:"column:connection_state;not null;default:'disconnected'"`
	LastError       *string `gorm:"column:last_error"`
	LastConnectedAt *string `gorm:"column:last_connected_at"`
	Revision        int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt       string  `gorm:"column:created_at;not null"`
	UpdatedAt       string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for Connector.
func (Connector) TableName() string {
	return "connectors"
}

// ConnectorWhitelist represents a row in the connector_whitelist table (DB-012).
type ConnectorWhitelist struct {
	ConnectorID string `gorm:"column:connector_id;primaryKey"`
	PeerID      string `gorm:"column:peer_id;primaryKey"`
	PeerKind    string `gorm:"column:peer_kind;not null;default:'dm'"`
	DisplayName string `gorm:"column:display_name;not null;default:''"`
	Note        string `gorm:"column:note;not null;default:''"`
	CreatedAt   string `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for ConnectorWhitelist.
func (ConnectorWhitelist) TableName() string {
	return "connector_whitelist"
}

// ConnectorBotACL represents a row in the connector_bot_acl table (DB-010).
type ConnectorBotACL struct {
	ConnectorID string `gorm:"column:connector_id;primaryKey"`
	BotID       string `gorm:"column:bot_id;primaryKey"`
}

// TableName returns the SQLite table name for ConnectorBotACL.
func (ConnectorBotACL) TableName() string {
	return "connector_bot_acl"
}

// ConnectorRoute represents a row in the connector_routes table (DB-011).
type ConnectorRoute struct {
	ConnectorID     string `gorm:"column:connector_id;primaryKey"`
	PeerID          string `gorm:"column:peer_id;primaryKey"`
	BotID           string `gorm:"column:bot_id;primaryKey"`
	ActiveSessionID string `gorm:"column:active_session_id;not null"`
	UpdatedAt       string `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for ConnectorRoute.
func (ConnectorRoute) TableName() string {
	return "connector_routes"
}

// OutboxItem represents a row in the outbox_items table (DB-021).
type OutboxItem struct {
	ID          string  `gorm:"column:id;primaryKey"`
	ConnectorID string  `gorm:"column:connector_id;not null"`
	PeerID      string  `gorm:"column:peer_id;not null"`
	SessionID   *string `gorm:"column:session_id"`
	RunID       *string `gorm:"column:run_id"`
	Kind        string  `gorm:"column:kind;not null"`
	IdemKey     string  `gorm:"column:idem_key;not null;uniqueIndex"`
	PayloadJSON string  `gorm:"column:payload_json;not null"`
	Status      string  `gorm:"column:status;not null;default:'pending'"`
	Attempts    int64   `gorm:"column:attempts;not null"`
	LastError   *string `gorm:"column:last_error"`
	NextRetryAt *string `gorm:"column:next_retry_at"`
	CreatedAt   string  `gorm:"column:created_at;not null"`
	UpdatedAt   string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for OutboxItem.
func (OutboxItem) TableName() string {
	return "outbox_items"
}

// ConnectorAuditLog represents a persisted connector invocation audit entry
// recorded in connector_audit_logs.
type ConnectorAuditLog struct {
	ID            string  `gorm:"column:id;primaryKey"`
	ConnectorID   *string `gorm:"column:connector_id"`
	ConnectorKind string  `gorm:"column:connector_kind;not null"`
	BotID         string  `gorm:"column:bot_id;not null"`
	BotName       string  `gorm:"column:bot_name;not null;default:''"`
	SessionID     *string `gorm:"column:session_id"`
	RunID         *string `gorm:"column:run_id"`
	Operation     string  `gorm:"column:operation;not null"`
	TargetRef     *string `gorm:"column:target_ref"`
	Outcome       string  `gorm:"column:outcome;not null"`
	Detail        string  `gorm:"column:detail;not null;default:''"`
	CreatedAt     string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for ConnectorAuditLog.
func (ConnectorAuditLog) TableName() string {
	return "connector_audit_logs"
}
