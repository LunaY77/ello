package model

// AllModels returns zero-value instances for all 45 Ello control-plane GORM
// entity structs in deterministic domain order. It is consumed by cmd/gen and
// schema verification tests.
func AllModels() []any {
	return []any{
		// Bot & Bot Folder (4)
		BotFolder{},
		Bot{},
		BotProject{},
		MemoryTidyRun{},
		// Workspace (5)
		Project{},
		Worktree{},
		CodeComment{},
		WorktreeLease{},
		RetiredWorktreeName{},
		// Session & Execution (6)
		Session{},
		SessionNode{},
		SessionRewind{},
		SessionHarnessThread{},
		Run{},
		RunQueueItem{},
		// Inbox (1)
		InboxItem{},
		// Work Items (5)
		WorkItem{},
		WorkItemComment{},
		WorkItemLink{},
		ItemDependency{},
		WorkItemShare{},
		// Collaboration & Mailbox (7)
		SwarmTask{},
		SwarmDispatch{},
		VerificationReceipt{},
		SwarmTelemetrySummary{},
		BotMessage{},
		MailboxDelivery{},
		EventWait{},
		// Connectors & Outbound Outbox (6)
		Connector{},
		ConnectorWhitelist{},
		ConnectorBotACL{},
		ConnectorRoute{},
		OutboxItem{},
		ConnectorAuditLog{},
		// Automations & OnceWaits (3)
		Automation{},
		AutomationRun{},
		OnceWait{},
		// Browser (2)
		BrowserProfile{},
		BrowserTab{},
		// GitHub Snapshots (1)
		GitHubObjectSnapshot{},
		// Devices & Pairing (2)
		PairedDevice{},
		PairingSession{},
		// System (3)
		ChangeEvent{},
		IdempotencyKey{},
		AppSetting{},
	}
}
