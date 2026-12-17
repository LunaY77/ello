// Package auth implements Ello's Ed25519 server identity persistence, one-time
// pairing protocol (ello://pair?v=1), revocable device Bearer tokens with
// bounded anti-resurrection caching, one-time SSE/WS stream tickets preserving
// full device scopes and host bindings, and control-plane services (devices,
// pairing, settings, events, health, and bootstrap).
package auth
