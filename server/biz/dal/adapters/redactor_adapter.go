package adapters

import (
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// SecretRedactorAdapter connects M1-A2's InMemorySecretRegistry and
// SecretRedactor to auth.SecretRegistrar and runtime SSE/log scrubbing.
type SecretRedactorAdapter struct {
	registry *eventbus.InMemorySecretRegistry
	redactor *eventbus.SecretRedactor
}

// NewSecretRedactorAdapter constructs a SecretRedactorAdapter with optional
// initial secrets pre-registered for dynamic scrubbing.
func NewSecretRedactorAdapter(initialSecrets ...string) *SecretRedactorAdapter {
	reg := eventbus.NewInMemorySecretRegistry(
		eventbus.DefaultMaxSecrets,
		eventbus.DefaultMinSecretLength,
		initialSecrets...,
	)
	return &SecretRedactorAdapter{
		registry: reg,
		redactor: eventbus.NewSecretRedactor(eventbus.WithRegistry(reg)),
	}
}

var _ authsvc.SecretRegistrar = (*SecretRedactorAdapter)(nil)

// RegisterSecret adds secret to the bounded LRU dynamic secret registry.
func (r *SecretRedactorAdapter) RegisterSecret(secret string) {
	if r == nil || r.registry == nil {
		return
	}
	r.registry.Register(secret)
}

// RedactText scrubs all static patterns and registered dynamic secrets from text.
func (r *SecretRedactorAdapter) RedactText(text string) string {
	if r == nil || r.redactor == nil {
		return text
	}
	return r.redactor.RedactText(text)
}

// RedactMap recursively scrubs sensitive keys, static patterns, and registered
// dynamic secrets from payload without mutating the input map.
func (r *SecretRedactorAdapter) RedactMap(payload map[string]any) map[string]any {
	if r == nil || r.redactor == nil || payload == nil {
		return payload
	}
	cleaned, ok := r.redactor.RedactValue(payload, nil, nil).(map[string]any)
	if !ok {
		return payload
	}
	return cleaned
}

// Redactor exposes the underlying M1-A2 SecretRedactor.
func (r *SecretRedactorAdapter) Redactor() *eventbus.SecretRedactor {
	if r == nil {
		return nil
	}
	return r.redactor
}
