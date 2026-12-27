// Package model defines GORM database entity structs for all Ello control-plane
// SQLite tables. Entities in this package are strictly isolated from IDL
// transport DTOs in server/biz/model.
package model

// AllModels returns zero-value instances for every Ello control-plane GORM
// entity struct in deterministic domain order. It is consumed by cmd/gen and
// schema verification tests.
func AllModels() []any {
	return []any{
		// Bot & Bot Folder
		BotFolder{},
		Bot{},
		BotProject{},
		MemoryTidyRun{},
		// Workspace
		Project{},
		Worktree{},
		CodeComment{},
		WorktreeLease{},
		RetiredWorktreeName{},
		// Session & Execution
		Session{},
		SessionNode{},
		SessionRewind{},
		SessionHarnessThread{},
		Run{},
		RunQueueItem{},
		// Inbox
		InboxItem{},
		// Work Items
		WorkItem{},
		WorkItemComment{},
		WorkItemLink{},
		WorkItemShare{},
		// Delegation, Mailbox & Event Waits
		DelegationTask{},
		DelegationDispatch{},
		BotMessage{},
		MailboxDelivery{},
		EventWait{},
		// Connectors & Outbound Outbox
		Connector{},
		ConnectorWhitelist{},
		ConnectorBotACL{},
		ConnectorRoute{},
		OutboxItem{},
		ConnectorAuditLog{},
		// Automations
		Automation{},
		AutomationRun{},
		// Browser
		BrowserProfile{},
		BrowserTab{},
		// GitHub Snapshots
		GitHubObjectSnapshot{},
		// Devices & Pairing
		PairedDevice{},
		PairingSession{},
		// Peer Federation
		PairedServer{},
		PeerOutbox{},
		PeerMutationReceipt{},
		PeerLink{},
		PeerAllowance{},
		// System
		ChangeEvent{},
		IdempotencyKey{},
		AppSetting{},
	}
}
