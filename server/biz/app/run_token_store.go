package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// RunTokenPrefix prefixes all single-run agent bearer tokens.
	RunTokenPrefix = middleware.AgentRunTokenPrefix
	// DefaultRunTokenTTL is the default validity window for a single-run token.
	DefaultRunTokenTTL = 6 * time.Hour
)

type runTokenEntry struct {
	hash      string
	scope     workitem.InternalCallerScope
	expiresAt time.Time
}

// RunTokenStore issues, verifies, and revokes single-run ELLO_RUN_TOKEN
// credentials for loopback-only RoleAgentRun authentication on /v1/*.
type RunTokenStore struct {
	mu      sync.RWMutex
	byHash  map[string]*runTokenEntry
	byRunID map[string]map[string]struct{}
	clock   func() time.Time
	onIssue func(rawToken string)
}

// RunTokenStoreOption configures optional behavior on RunTokenStore.
type RunTokenStoreOption func(*RunTokenStore)

// WithRunTokenClock overrides the wall clock used for TTL checks (for tests).
func WithRunTokenClock(clock func() time.Time) RunTokenStoreOption {
	return func(s *RunTokenStore) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithRunTokenSecretRegistrar registers each minted token with SecretRedactor
// so raw ELLO_RUN_TOKEN values are never leaked in SSE frames or logs.
func WithRunTokenSecretRegistrar(fn func(rawToken string)) RunTokenStoreOption {
	return func(s *RunTokenStore) {
		s.onIssue = fn
	}
}

// NewRunTokenStore constructs an empty in-memory RunTokenStore.
func NewRunTokenStore(opts ...RunTokenStoreOption) *RunTokenStore {
	s := &RunTokenStore{
		byHash:  make(map[string]*runTokenEntry),
		byRunID: make(map[string]map[string]struct{}),
		clock:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Issue mints a cryptographically random single-run ELLO_RUN_TOKEN bound to scope.
func (s *RunTokenStore) Issue(scope workitem.InternalCallerScope, ttl time.Duration) (string, error) {
	if strings.TrimSpace(scope.RunID) == "" || strings.TrimSpace(scope.SessionID) == "" || strings.TrimSpace(scope.BotID) == "" {
		return "", errors.New("run token scope requires non-empty run_id, session_id, and bot_id")
	}
	if ttl <= 0 {
		ttl = DefaultRunTokenTTL
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := RunTokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	hash := hashRunToken(token)
	scopeCopy := cloneCallerScope(scope)

	s.mu.Lock()
	s.byHash[hash] = &runTokenEntry{
		hash:      hash,
		scope:     scopeCopy,
		expiresAt: s.clock().Add(ttl),
	}
	if s.byRunID[scope.RunID] == nil {
		s.byRunID[scope.RunID] = make(map[string]struct{})
	}
	s.byRunID[scope.RunID][hash] = struct{}{}
	onIssue := s.onIssue
	s.mu.Unlock()

	if onIssue != nil {
		onIssue(token)
	}
	return token, nil
}

// RegisterStatic registers a caller-supplied run token for local integration or
// black-box runtime tests, returning an error if rawToken or scope is invalid.
func (s *RunTokenStore) RegisterStatic(rawToken string, scope workitem.InternalCallerScope, ttl time.Duration) error {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return errors.New("run token must not be empty")
	}
	if strings.TrimSpace(scope.RunID) == "" || strings.TrimSpace(scope.SessionID) == "" || strings.TrimSpace(scope.BotID) == "" {
		return errors.New("run token scope requires non-empty run_id, session_id, and bot_id")
	}
	if ttl <= 0 {
		ttl = DefaultRunTokenTTL
	}
	hash := hashRunToken(trimmed)
	scopeCopy := cloneCallerScope(scope)

	s.mu.Lock()
	s.byHash[hash] = &runTokenEntry{
		hash:      hash,
		scope:     scopeCopy,
		expiresAt: s.clock().Add(ttl),
	}
	if s.byRunID[scope.RunID] == nil {
		s.byRunID[scope.RunID] = make(map[string]struct{})
	}
	s.byRunID[scope.RunID][hash] = struct{}{}
	onIssue := s.onIssue
	s.mu.Unlock()

	if onIssue != nil {
		onIssue(trimmed)
	}
	return nil
}

// VerifyRunToken validates rawToken and returns a defensive copy of its bound
// InternalCallerScope, rejecting missing, unknown, or expired tokens.
func (s *RunTokenStore) VerifyRunToken(_ context.Context, rawToken string) (*workitem.InternalCallerScope, error) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil, errno.AuthUnauthenticated.WithMessage("Missing ELLO_RUN_TOKEN.")
	}
	hash := hashRunToken(trimmed)
	now := s.clock()

	s.mu.RLock()
	entry, ok := s.byHash[hash]
	if !ok || entry == nil {
		s.mu.RUnlock()
		return nil, errno.AuthUnauthenticated.WithMessage("Invalid or revoked ELLO_RUN_TOKEN.")
	}
	expired := !now.Before(entry.expiresAt)
	scopeCopy := cloneCallerScope(entry.scope)
	s.mu.RUnlock()

	if expired {
		s.Revoke(trimmed)
		return nil, errno.AuthUnauthenticated.WithMessage("Expired ELLO_RUN_TOKEN.")
	}
	return &scopeCopy, nil
}

// Revoke invalidates rawToken immediately.
func (s *RunTokenStore) Revoke(rawToken string) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return
	}
	hash := hashRunToken(trimmed)
	s.mu.Lock()
	if entry, ok := s.byHash[hash]; ok && entry != nil {
		delete(s.byHash, hash)
		if set := s.byRunID[entry.scope.RunID]; set != nil {
			delete(set, hash)
			if len(set) == 0 {
				delete(s.byRunID, entry.scope.RunID)
			}
		}
	}
	s.mu.Unlock()
}

// RevokeByRun invalidates all tokens issued for runID.
func (s *RunTokenStore) RevokeByRun(runID string) {
	if strings.TrimSpace(runID) == "" {
		return
	}
	s.mu.Lock()
	if set := s.byRunID[runID]; set != nil {
		for hash := range set {
			delete(s.byHash, hash)
		}
		delete(s.byRunID, runID)
	}
	s.mu.Unlock()
}

// HasRun reports whether runID currently has at least one active token.
func (s *RunTokenStore) HasRun(runID string) bool {
	if s == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	s.mu.RLock()
	set := s.byRunID[runID]
	has := len(set) > 0
	s.mu.RUnlock()
	return has
}

// Clear revokes every active run token (called during server shutdown).
func (s *RunTokenStore) Clear() {
	s.mu.Lock()
	clear(s.byHash)
	clear(s.byRunID)
	s.mu.Unlock()
}

func hashRunToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func cloneCallerScope(in workitem.InternalCallerScope) workitem.InternalCallerScope {
	out := workitem.InternalCallerScope{
		RunID:     in.RunID,
		SessionID: in.SessionID,
		BotID:     in.BotID,
	}
	if in.ProjectID != nil {
		v := *in.ProjectID
		out.ProjectID = &v
	}
	if in.WorktreeID != nil {
		v := *in.WorktreeID
		out.WorktreeID = &v
	}
	if in.SwarmID != nil {
		v := *in.SwarmID
		out.SwarmID = &v
	}
	if in.DispatchID != nil {
		v := *in.DispatchID
		out.DispatchID = &v
	}
	return out
}
