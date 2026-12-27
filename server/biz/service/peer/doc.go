// Package peer implements multi-machine peer-to-peer federation across
// autonomous Ello control-plane daemons (ello-server).
//
// Core architectural, security, and protocol invariants:
//   - Mutual Ed25519 trust & revision fencing: peer pairing (POST /v1/peers/codes,
//     POST /v1/peers/join, POST /v1/peers/exchange) performs bidirectional Ed25519
//     challenge-signature verification and issues directional tunnel tokens whose
//     inbound values are stored strictly as SHA-256 digests and outbound values are
//     encrypted at rest with AES-256-GCM and registered with SecretRedactor.
//     Revoking a peer increments trust_revision, disconnects active tunnels with
//     WebSocket close code 4401, and fail-closed trips pending peer_links.
//   - Zero-inbound full-duplex WebSocket tunnel (PeerTransport): a single
//     authenticated WebSocket connection (/v1/peers/tunnel, 1 MiB frame ceiling)
//     multiplexes bidirectional RPCs across explicit "channel" envelopes ("peer"
//     active; "exec" reserved). When both peers expose reachable endpoints,
//     lexicographical server_id tie-breaking converges deterministically onto a
//     single connection; NATed machines with zero inbound ports dial outbound and
//     receive reverse mail, delegation, and operator proxy calls over that socket.
//   - Lid-sleep & half-open zombie TCP defense: tunnels send 15-second keepalive
//     pings with a 45-second read timeout, detect system sleep wall-clock jumps
//     to proactively reset stale sockets on wake, reconnect with 1s..15s jittered
//     exponential backoff, and halt immediately on 4401/4403 close codes.
//   - Durable peer_outbox & peer_mutation_receipts: outbound federation mutations
//     commit atomically in the same SQLite WriteTx as local business state,
//     coalesce intermediate status updates via coalesce_key, isolate permanent
//     poison errors per conversation_key (held_reason) without blocking sibling
//     conversations, and deduplicate receiver execution by (caller_server_id,
//     request_id, payload_hash) before acknowledging after local wakeups commit.
//   - 1-hop federation & host-only peer_ask gate: origin_hop is strictly bounded
//     to 1 (blocking A -> B -> C forwarding loops), and unapproved inbound
//     remote questions/delegations enter inbox_items (kind="peer_ask") with
//     plain-text anti-injection sanitization and host-credential-only resolution.
package peer
