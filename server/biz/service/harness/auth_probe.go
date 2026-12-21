package harness

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

// NormalizeHarnessID maps canonical harness identifiers and known aliases
// (such as "antigravity" -> "agy") to their registered sse.HarnessID.
func NormalizeHarnessID(raw string) (sse.HarnessID, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(sse.HarnessNative):
		return sse.HarnessNative, true
	case string(sse.HarnessClaude):
		return sse.HarnessClaude, true
	case string(sse.HarnessCodex):
		return sse.HarnessCodex, true
	case string(sse.HarnessAgy), "antigravity":
		return sse.HarnessAgy, true
	default:
		return "", false
	}
}

// ResolveAuthMode returns the live probed core.AuthMode for harnessID using
// cached probe snapshots when fresh or probing only that single registered
// adapter on demand (never stalling unrelated adapters).
//
// Fail-closed invariant: unrecognized or unregistered harnesses return
// core.AuthModeUnknown so downstream safety guardrails default to protection.
func (r *Registry) ResolveAuthMode(ctx context.Context, harnessID string) (core.AuthMode, error) {
	hid, ok := NormalizeHarnessID(harnessID)
	if !ok {
		return core.AuthModeUnknown, nil
	}
	if hid == sse.HarnessNative {
		return core.AuthModeAPIKey, nil
	}
	if r == nil {
		return core.AuthModeUnknown, nil
	}

	r.mu.RLock()
	adapter, registered := r.adapters[hid]
	cached, hasCached := r.cached[hid]
	epoch := r.epochs[hid]
	r.mu.RUnlock()

	if !registered || adapter == nil {
		return core.AuthModeUnknown, nil
	}

	stale := false
	if hasCached {
		if checker, ok := adapter.(cacheFreshnessChecker); ok {
			stale = checker.IsProbeCacheStale()
		}
	}
	if hasCached && !stale {
		if cached.AuthMode != "" {
			return cached.AuthMode, nil
		}
		return core.AuthModeUnknown, nil
	}

	res, err := adapter.Probe(ctx)
	if err != nil {
		return core.AuthModeUnknown, err
	}
	r.mu.Lock()
	if r.epochs[hid] == epoch {
		r.cached[hid] = res
	}
	r.mu.Unlock()

	if res.AuthMode == "" {
		return core.AuthModeUnknown, nil
	}
	return res.AuthMode, nil
}
