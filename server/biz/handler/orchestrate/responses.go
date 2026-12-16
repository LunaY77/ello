package orchestrate

import (
	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
)

// InternalSwarmSpawnResponse is the response envelope for POST /internal/v1/swarm/spawn.
type InternalSwarmSpawnResponse struct {
	OK       bool                   `json:"ok"`
	SwarmID  string                 `json:"swarm_id"`
	Items    []svc.SwarmSpawnResult `json:"items"`
	Task     *svc.SwarmTaskView     `json:"task,omitempty"`
	Dispatch *svc.SwarmDispatchView `json:"dispatch,omitempty"`
}

// InternalSwarmStatusResponse is the response envelope for POST /internal/v1/swarm/status.
type InternalSwarmStatusResponse struct {
	OK             bool                    `json:"ok"`
	SwarmID        string                  `json:"swarm_id"`
	Tasks          []svc.SwarmTaskView     `json:"tasks"`
	Dispatches     []svc.SwarmDispatchView `json:"dispatches"`
	CountsByStatus map[string]int          `json:"counts_by_status"`
}

// InternalSwarmReassignResponse is the response envelope for POST /internal/v1/swarm/reassign.
type InternalSwarmReassignResponse struct {
	OK                  bool                  `json:"ok"`
	Task                svc.SwarmTaskView     `json:"task"`
	Dispatch            svc.SwarmDispatchView `json:"dispatch"`
	WokeRunID           *string               `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string               `json:"delivery_disposition,omitempty"`
}

// InternalSwarmCompleteResponse is the response envelope for POST /internal/v1/swarm/complete.
type InternalSwarmCompleteResponse struct {
	OK       bool                  `json:"ok"`
	Task     svc.SwarmTaskView     `json:"task"`
	Dispatch svc.SwarmDispatchView `json:"dispatch"`
}

// InternalSwarmSubmitResponse is the response envelope for POST /internal/v1/swarm/submit.
type InternalSwarmSubmitResponse struct {
	OK   bool                         `json:"ok"`
	Data svc.SwarmVerificationOutcome `json:"data"`
}

// InternalSwarmReviewResponse is the response envelope for POST /internal/v1/swarm/review.
type InternalSwarmReviewResponse struct {
	OK   bool                         `json:"ok"`
	Data svc.SwarmVerificationOutcome `json:"data"`
}

// InternalMailSendResponse is the response envelope for POST /internal/v1/mail/send.
type InternalMailSendResponse struct {
	OK                  bool               `json:"ok"`
	Message             svc.BotMessageView `json:"message"`
	WokeSessionID       *string            `json:"woke_session_id,omitempty"`
	WokeRunID           *string            `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string            `json:"delivery_disposition,omitempty"`
}

// InternalMailAskResponse is the response envelope for POST /internal/v1/mail/ask.
type InternalMailAskResponse struct {
	OK       bool                `json:"ok"`
	Status   svc.MailAskStatus   `json:"status"`
	WakeMode svc.MailWakeMode    `json:"wake_mode"`
	Message  svc.BotMessageView  `json:"message"`
	Reply    *svc.BotMessageView `json:"reply,omitempty"`
}

// InternalMailInboxResponse is the response envelope for POST /internal/v1/mail/inbox.
type InternalMailInboxResponse struct {
	OK    bool                 `json:"ok"`
	Items []svc.BotMessageView `json:"items"`
}

// InternalMailReplyResponse is the response envelope for POST /internal/v1/mail/reply.
type InternalMailReplyResponse struct {
	OK                  bool               `json:"ok"`
	Message             svc.BotMessageView `json:"message"`
	WokeSessionID       *string            `json:"woke_session_id,omitempty"`
	WokeRunID           *string            `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string            `json:"delivery_disposition,omitempty"`
}
