// Package pairing centralizes Ello's canonical device pairing protocol
// primitives shared by control-plane auth services and execution nodes:
//   - Strict unpadded base64url encoding/decoding (anti-malleability)
//   - Ed25519 pairing-exchange challenge signing and fingerprint verification
//   - Canonical ello://pair?v=1 URI formatting, strict anti-smuggling parsing,
//     and endpoint normalization backed by pkg/netguard network classification.
package pairing
