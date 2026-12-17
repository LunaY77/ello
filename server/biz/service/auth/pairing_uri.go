package auth

import "github.com/LunaY77/ello/server/pkg/pairing"

// ParsedPairingURI holds the validated fields decoded from ello://pair?v=1&....
type ParsedPairingURI = pairing.ParsedURI

// FormatPairingURI builds a canonical ello://pair?v=1&e=...&c=...&fp=...&r=<u|n>&x=<unix>[&m=r] URI.
func FormatPairingURI(endpoint, code, fingerprint, role string, expiresUnix int64, transportHint string) (string, error) {
	return pairing.FormatURI(endpoint, code, fingerprint, role, expiresUnix, transportHint)
}

// ParsePairingURI strictly parses and validates an ello://pair?v=1&... URI,
// rejecting authority smuggling (userinfo/port/fragment), duplicate query keys,
// malleable base64url, endpoint URL smuggling, and public cleartext HTTP.
func ParsePairingURI(rawURI string) (*ParsedPairingURI, error) {
	return pairing.ParseURI(rawURI)
}

// NormalizePairingEndpoint normalizes a configured pairing address or listen
// host/port into a clean endpoint URL without a trailing slash.
func NormalizePairingEndpoint(pairingAddress, fallbackHost string, fallbackPort int) string {
	return pairing.NormalizeEndpoint(pairingAddress, fallbackHost, fallbackPort)
}
