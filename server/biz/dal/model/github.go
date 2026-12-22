package model

// GitHubObjectSnapshot represents a row in the github_object_snapshots table (DB-014).
type GitHubObjectSnapshot struct {
	ID                string  `gorm:"column:id;primaryKey"`
	Host              string  `gorm:"column:host;not null;default:'github.com';uniqueIndex:uq_github_object_snapshots_ref"`
	Owner             string  `gorm:"column:owner;not null;uniqueIndex:uq_github_object_snapshots_ref"`
	Repo              string  `gorm:"column:repo;not null;uniqueIndex:uq_github_object_snapshots_ref"`
	Kind              string  `gorm:"column:kind;not null;default:'pr';uniqueIndex:uq_github_object_snapshots_ref"`
	Number            int64   `gorm:"column:number;not null;uniqueIndex:uq_github_object_snapshots_ref"`
	Title             string  `gorm:"column:title;not null;default:''"`
	URL               string  `gorm:"column:url;not null;default:''"`
	State             string  `gorm:"column:state;not null;default:'open'"`
	Mergeable         string  `gorm:"column:mergeable;not null;default:'unknown'"`
	CIStatus          string  `gorm:"column:ci_status;not null;default:'pending'"`
	CISummary         string  `gorm:"column:ci_summary;not null;default:''"`
	UnresolvedThreads int64   `gorm:"column:unresolved_threads;not null"`
	HeadSHA           *string `gorm:"column:head_sha"`
	BaseBranch        *string `gorm:"column:base_branch"`
	ETag              *string `gorm:"column:etag"`
	SyncedAt          string  `gorm:"column:synced_at;not null"`
	UpdatedAt         string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for GitHubObjectSnapshot.
func (GitHubObjectSnapshot) TableName() string {
	return "github_object_snapshots"
}
