// Package connector provides thin Hertz HTTP handlers for the unified
// connector control-plane, webhook, and GitHub routes (/v1/connectors/*,
// /v1/github/*).
package connector

import (
	"encoding/json"
	"fmt"

	"github.com/cloudwego/hertz/pkg/app"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	conngh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultConnectorLimit = 50
	maxConnectorLimit     = 200
)

// Config injects domain services and middleware ports into Handler.
type Config struct {
	Manager      *conncore.Manager
	GitHub       *conngh.Service
	DrainChecker middleware.DrainChecker
	Redactor     conncore.SecretRedactor
}

// Handler wires the unified connector and GitHub control-plane routes.
type Handler struct {
	manager      *conncore.Manager
	github       *conngh.Service
	drainChecker middleware.DrainChecker
	redactor     conncore.SecretRedactor
}

// NewHandler constructs a thin Connector Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		manager:      cfg.Manager,
		github:       cfg.GitHub,
		drainChecker: cfg.DrainChecker,
		redactor:     cfg.Redactor,
	}
}

func connScopeFromAgentScope(a *middleware.AgentScope) *conncore.CallerScope {
	if a == nil {
		return nil
	}
	return &conncore.CallerScope{
		RunID:      a.RunID,
		SessionID:  a.SessionID,
		BotID:      a.BotID,
		ProjectID:  a.ProjectID,
		SwarmID:    a.SwarmID,
		DispatchID: a.DispatchID,
	}
}

func (h *Handler) activeRedactor() conncore.SecretRedactor {
	if h.redactor != nil {
		return h.redactor
	}
	if h.manager != nil {
		return h.manager.Redactor()
	}
	return nil
}

func (h *Handler) redactText(text string) string {
	if text == "" {
		return text
	}
	if r := h.activeRedactor(); r != nil {
		return r.RedactText(text)
	}
	return text
}

func (h *Handler) sanitizeError(err error) *errno.Error {
	e := errno.FromError(err)
	if r := h.activeRedactor(); r != nil {
		e = e.WithMessage(r.RedactText(e.Detail()))
		if det := e.Details(); len(det) > 0 {
			redacted := make(map[string]string, len(det))
			for k, v := range det {
				redacted[k] = r.RedactText(v)
			}
			e = e.WithDetails(redacted)
		}
	}
	return e
}

func (h *Handler) writeError(c *app.RequestContext, err error) {
	middleware.SetErrorRedactor(c, h.redactText)
	pack.Error(c, h.sanitizeError(err))
}

func (h *Handler) checkDraining() bool {
	if h.drainChecker != nil && h.drainChecker.IsDraining() {
		return true
	}
	return h.manager != nil && h.manager.IsDraining()
}

func rejectNullFields(fields pack.FieldSet, baseErr errno.Spec, keys ...string) error {
	for _, k := range keys {
		if fields.IsNull(k) {
			msg := fmt.Sprintf("Field %q cannot be null.", k)
			return baseErr.WithMessage(msg).
				WithFields(errno.FieldError{
					Path:    "/" + k,
					Reason:  "null_not_allowed",
					Message: msg,
				}).
				WithDetails(map[string]string{"field": k})
		}
	}
	return nil
}

func validatePageLimit32(raw *int32) (int, error) {
	if raw == nil {
		return defaultConnectorLimit, nil
	}
	val := int(*raw)
	if val < 1 || val > maxConnectorLimit {
		return 0, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxConnectorLimit))
	}
	return val, nil
}

func structToRawJSON(st *structpb.Struct) (json.RawMessage, error) {
	if st == nil {
		return nil, nil
	}
	raw, err := st.MarshalJSON()
	if err != nil {
		return nil, errno.ValidationError.WithMessage("JSON object field could not be serialized.")
	}
	return json.RawMessage(raw), nil
}
