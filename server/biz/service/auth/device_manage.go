package auth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bytedance/sonic"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListDevices lists paired devices without leaking token hashes or secrets.
func (s *DeviceAuthService) ListDevices(ctx context.Context, includeRevoked bool) (*authmodel.DeviceListResponse, error) {
	rows, err := s.devices.List(ctx, dal.DeviceFilter{IncludeRevoked: includeRevoked})
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	byDevice, byHost := s.collectOnlineHosts()
	items := make([]*authmodel.DeviceView, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.toDeviceView(row, byDevice, byHost))
	}
	return &authmodel.DeviceListResponse{Items: items}, nil
}

// RenameDevice updates a paired device's display name after rejecting blank or
// control-character names (returning 422 VALIDATION_ERROR).
func (s *DeviceAuthService) RenameDevice(ctx context.Context, deviceID, rawName string) (*authmodel.DeviceView, error) {
	trimmedID := strings.TrimSpace(deviceID)
	if trimmedID == "" {
		return nil, errno.ValidationError.WithMessage("device_id must not be empty.")
	}
	newName, err := ValidateDeviceName(rawName)
	if err != nil {
		return nil, err
	}
	updated, err := s.devices.Rename(ctx, trimmedID, newName)
	if errors.Is(err, errno.ResourceNotFound) {
		return nil, errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("device '%s' was not found.", trimmedID)).
			WithDetails(map[string]string{"entity": "device", "entity_id": trimmedID})
	}
	if err != nil {
		return nil, fmt.Errorf("rename device: %w", err)
	}
	byDevice, byHost := s.collectOnlineHosts()
	return s.toDeviceView(updated, byDevice, byHost), nil
}

// RevokeDevice marks deviceID revoked, advances the anti-resurrection
// revocation generation & tombstone, invalidates pending stream tickets, and
// synchronously kicks all active WS (4401) and SSE connections for deviceID.
func (s *DeviceAuthService) RevokeDevice(ctx context.Context, deviceID string) (*authmodel.DeviceView, error) {
	trimmedID := strings.TrimSpace(deviceID)
	if trimmedID == "" {
		return nil, errno.ValidationError.WithMessage("device_id must not be empty.")
	}
	revoked, err := s.devices.Revoke(ctx, trimmedID)
	if errors.Is(err, errno.ResourceNotFound) {
		return nil, errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("device '%s' was not found.", trimmedID)).
			WithDetails(map[string]string{"entity": "device", "entity_id": trimmedID})
	}
	if err != nil {
		return nil, fmt.Errorf("revoke device: %w", err)
	}

	s.cacheEvictRevoked(trimmedID)
	s.streamTickets.RevokeDevice(trimmedID)
	if s.revocationNotify != nil {
		s.revocationNotify.KickDevice(trimmedID, constants.WSCloseDeviceRevoked, "Device revoked")
	}
	return s.toDeviceView(revoked, nil, nil), nil
}

func (s *DeviceAuthService) collectOnlineHosts() (map[string]OnlineHostInfo, map[string]OnlineHostInfo) {
	byDevice := make(map[string]OnlineHostInfo)
	byHost := make(map[string]OnlineHostInfo)
	if s.onlineHosts == nil {
		return byDevice, byHost
	}
	for _, info := range s.onlineHosts.ListOnlineHosts() {
		byHost[info.HostID] = info
		if info.DeviceID != "" {
			byDevice[info.DeviceID] = info
		}
	}
	return byDevice, byHost
}

func (s *DeviceAuthService) toDeviceView(
	row *model.PairedDevice,
	byDevice, byHost map[string]OnlineHostInfo,
) *authmodel.DeviceView {
	hostID := cloneStringPtr(row.HostID)
	capabilities := []string{}
	online := false

	if row.RevokedAt == nil {
		if info, ok := byDevice[row.ID]; ok {
			hid := info.HostID
			hostID = &hid
			capabilities = append([]string{}, info.Capabilities...)
			online = true
		} else if hostID != nil {
			if info, ok := byHost[*hostID]; ok {
				capabilities = append([]string{}, info.Capabilities...)
				online = true
			}
		}
		if !online && s.revocationNotify != nil && s.revocationNotify.HasDeviceConnections(row.ID) {
			online = true
		}
		if !online && s.hasActiveSSE(row.ID) {
			online = true
		}
	}

	return &authmodel.DeviceView{
		Id:           row.ID,
		Name:         row.Name,
		Role:         row.Role,
		Scopes:       unmarshalScopesJSON(row.ScopesJSON),
		TokenPrefix:  row.TokenPrefix,
		Platform:     row.Platform,
		PublicKey:    cloneStringPtr(row.PublicKey),
		HostId:       hostID,
		Online:       online,
		Capabilities: capabilities,
		CreatedAt:    row.CreatedAt,
		LastSeenAt:   cloneStringPtr(row.LastSeenAt),
		RevokedAt:    cloneStringPtr(row.RevokedAt),
		LastIp:       cloneStringPtr(row.LastIP),
	}
}

func marshalScopesJSON(scopes []string) (string, error) {
	if len(scopes) == 0 {
		return "[]", nil
	}
	raw, err := sonic.MarshalString(scopes)
	if err != nil {
		return "", fmt.Errorf("marshal scopes json: %w", err)
	}
	return raw, nil
}

func unmarshalScopesJSON(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("malformed device scopes_json; falling back to empty scopes", "error", err)
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func buildPairedDeviceRow(
	identity *ServerIdentity,
	sessionRow *model.PairingSession,
	req *authmodel.PairingExchangeRequest,
	deviceName, clientIP string,
	now time.Time,
) (*model.PairedDevice, []string, string, string, error) {
	deviceID, err := GenerateIDAtChecked(constants.PrefixDevice, now)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("generate device id: %w", err)
	}
	var secretBytes [32]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return nil, nil, "", "", fmt.Errorf("generate device token secret: %w", err)
	}
	rawSecret := B64URLEncodeNoPad(secretBytes[:])
	deviceToken, err := BuildDeviceToken(deviceID, rawSecret)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("build device token: %w", err)
	}

	scopes := unmarshalScopesJSON(sessionRow.ScopesJSON)
	if len(scopes) == 0 {
		scopes = DefaultRoleScopes(sessionRow.Role)
	}
	scopesJSON, err := marshalScopesJSON(scopes)
	if err != nil {
		return nil, nil, "", "", err
	}
	nowISO := FormatUTCISO(now)
	row := &model.PairedDevice{
		ID:          deviceID,
		Name:        deviceName,
		Role:        sessionRow.Role,
		ScopesJSON:  scopesJSON,
		TokenHash:   ComputeTokenHash(identity.ServerPepper, rawSecret),
		TokenPrefix: ExtractTokenPrefix(deviceID),
		Platform:    req.GetPlatform(),
		PublicKey:   trimOptionalString(req.PublicKey),
		HostID:      trimOptionalString(req.HostId),
		CreatedAt:   nowISO,
		LastSeenAt:  &nowISO,
		LastIP:      trimStringPtr(clientIP),
	}
	return row, scopes, deviceToken, rawSecret, nil
}

func trimOptionalString(p *string) *string {
	if p == nil {
		return nil
	}
	return trimStringPtr(*p)
}

func trimStringPtr(raw string) *string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil
	}
	return &v
}
