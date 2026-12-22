package model

// PairedDevice represents a row in the paired_devices table (DB-023).
// Only HMAC-SHA256 token hashes are persisted; raw tokens are never stored.
type PairedDevice struct {
	ID          string  `gorm:"column:id;primaryKey"`
	Name        string  `gorm:"column:name;not null"`
	Role        string  `gorm:"column:role;not null"`
	ScopesJSON  string  `gorm:"column:scopes_json;not null;default:'[]'"`
	TokenHash   string  `gorm:"column:token_hash;not null"`
	TokenPrefix string  `gorm:"column:token_prefix;not null"`
	Platform    string  `gorm:"column:platform;not null"`
	PublicKey   *string `gorm:"column:public_key"`
	HostID      *string `gorm:"column:host_id"`
	CreatedAt   string  `gorm:"column:created_at;not null"`
	LastSeenAt  *string `gorm:"column:last_seen_at"`
	RevokedAt   *string `gorm:"column:revoked_at"`
	LastIP      *string `gorm:"column:last_ip"`
}

// TableName returns the SQLite table name for PairedDevice.
func (PairedDevice) TableName() string {
	return "paired_devices"
}

// PairingSession represents a row in the pairing_sessions table (DB-024).
// Stores only the SHA-256 hash of one-time pairing codes consumed atomically.
type PairingSession struct {
	ID                 string  `gorm:"column:id;primaryKey"`
	CodeHash           string  `gorm:"column:code_hash;not null;uniqueIndex:uq_pairing_sessions_code_hash"`
	Role               string  `gorm:"column:role;not null"`
	Label              *string `gorm:"column:label"`
	ScopesJSON         string  `gorm:"column:scopes_json;not null;default:'[]'"`
	TransportHint      string  `gorm:"column:transport_hint;not null;default:'direct'"`
	ExpiresAt          string  `gorm:"column:expires_at;not null"`
	ConsumedAt         *string `gorm:"column:consumed_at"`
	ConsumedByDeviceID *string `gorm:"column:consumed_by_device_id"`
	CreatedAt          string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for PairingSession.
func (PairingSession) TableName() string {
	return "pairing_sessions"
}
