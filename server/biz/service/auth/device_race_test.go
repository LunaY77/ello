package auth

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type raceNotifier struct {
	mu    sync.Mutex
	kicks []struct {
		deviceID  string
		closeCode int
		reason    string
	}
}

func (n *raceNotifier) KickDevice(deviceID string, closeCode int, reason string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.kicks = append(n.kicks, struct {
		deviceID  string
		closeCode int
		reason    string
	}{deviceID: deviceID, closeCode: closeCode, reason: reason})
	return 1
}

func (n *raceNotifier) HasDeviceConnections(string) bool { return false }

// TestRevocationPreventsCacheResurrectionRace reproduces the race where an
// in-flight cold-cache GetByID reads an active row just before RevokeDevice
// commits, then attempts to write the stale entry back to activeCache.
func TestRevocationPreventsCacheResurrectionRace(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	idStore := NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "RaceBrain", nil)
	notifier := &raceNotifier{}
	svc := NewDeviceAuthService(DeviceAuthConfig{
		DB:                 pair,
		IdentityStore:      idStore,
		RevocationNotifier: notifier,
	})

	ttl := int32(300)
	codeResp, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client", TtlSeconds: &ttl})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsed, err := ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	exResp, err := svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  B64URLEncodeNoPad([]byte("fedcba9876543210")),
		DeviceName: "iPad",
		Platform:   "macos",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}

	ticketResp, err := svc.IssueStreamTicket(ctx, &middleware.Principal{
		Kind:     "device",
		DeviceID: exResp.GetDeviceId(),
		Role:     middleware.RoleUIClient,
	}, "events")
	if err != nil {
		t.Fatalf("IssueStreamTicket: %v", err)
	}

	onRead := make(chan struct{})
	releaseRead := make(chan struct{})
	var armed atomic.Bool
	armed.Store(true)
	svc.onAfterColdRead = func(string) {
		if armed.CompareAndSwap(true, false) {
			close(onRead)
			<-releaseRead
		}
	}

	svc.ClearCache()

	verifyDone := make(chan error, 1)
	go func() {
		_, vErr := svc.VerifyBearerToken(ctx, exResp.GetDeviceToken(), "127.0.0.1")
		verifyDone <- vErr
	}()

	<-onRead
	if _, err := svc.RevokeDevice(ctx, exResp.GetDeviceId()); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	close(releaseRead)

	if vErr := <-verifyDone; !errors.Is(vErr, errno.AuthUnauthenticated) {
		t.Fatalf("in-flight VerifyBearerToken after concurrent revocation = %v, want UNAUTHORIZED", vErr)
	}
	if _, vErr := svc.VerifyBearerToken(ctx, exResp.GetDeviceToken(), "127.0.0.1"); !errors.Is(vErr, errno.AuthUnauthenticated) {
		t.Fatalf("post-revocation VerifyBearerToken = %v, want UNAUTHORIZED", vErr)
	}
	if _, tErr := svc.VerifyStreamTicket(ctx, ticketResp.GetTicket(), "events"); !errors.Is(tErr, errno.AuthUnauthenticated) {
		t.Fatalf("revoked device stream ticket = %v, want UNAUTHORIZED", tErr)
	}

	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	if len(notifier.kicks) != 1 || notifier.kicks[0].closeCode != constants.WSCloseDeviceRevoked || notifier.kicks[0].deviceID != exResp.GetDeviceId() {
		t.Fatalf("expected 4401 kick for %s, got %+v", exResp.GetDeviceId(), notifier.kicks)
	}
}
