package auth

// RevocationNotifier disconnects active realtime channels (WebSocket with 4401
// and active Global SSE subscriptions) when a device is revoked.
type RevocationNotifier interface {
	KickDevice(deviceID string, closeCode int, reason string) int
	HasDeviceConnections(deviceID string) bool
}

// OnlineHostInfo summarizes an online execution node for GET /v1/devices.
type OnlineHostInfo struct {
	HostID       string
	DeviceID     string
	Capabilities []string
}

// OnlineHostProvider exposes live execution host summaries for device listing
// and control-plane health checks.
type OnlineHostProvider interface {
	ListOnlineHosts() []OnlineHostInfo
}

// SecretRegistrar is an optional narrow seam allowing ServerIdentityStore and
// DeviceAuthService to register high-entropy secrets with an external redactor.
type SecretRegistrar interface {
	RegisterSecret(secret string)
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
