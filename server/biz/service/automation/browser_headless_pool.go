package automation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// HeadlessBrowserPoolConfig tunes headless profile concurrency and eviction.
type HeadlessBrowserPoolConfig struct {
	MaxProfiles int
	IdleTTL     time.Duration
}

type profileLease struct {
	profileID  string
	profileDir string
	mu         sync.Mutex
	lastUsed   time.Time
}

// HeadlessBrowserPool isolates per-profile disk directories under
// <elloHome>/browser/profiles/<profile_id>, serializes operations per profile,
// and tears down child processes cleanly on Close.
type HeadlessBrowserPool struct {
	profilesRoot string
	driver       *HeadlessDriver
	maxProfiles  int
	idleTTL      time.Duration
	clock        func() time.Time

	mu     sync.Mutex
	leases map[string]*profileLease
	closed bool
}

// NewHeadlessBrowserPool constructs a HeadlessBrowserPool rooted at elloHome.
func NewHeadlessBrowserPool(
	elloHome string,
	driver *HeadlessDriver,
	cfg HeadlessBrowserPoolConfig,
	clock func() time.Time,
) *HeadlessBrowserPool {
	if driver == nil {
		driver = NewHeadlessDriver("", nil, nil)
	}
	if cfg.MaxProfiles < 1 {
		cfg.MaxProfiles = defaultHeadlessMaxProfs
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = defaultHeadlessIdleTTL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &HeadlessBrowserPool{
		profilesRoot: filepath.Join(elloHome, "browser", "profiles"),
		driver:       driver,
		maxProfiles:  cfg.MaxProfiles,
		idleTTL:      cfg.IdleTTL,
		clock:        clock,
		leases:       make(map[string]*profileLease),
	}
}

// ActiveProfileCount returns the number of active cached profile leases.
func (p *HeadlessBrowserPool) ActiveProfileCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.leases)
}

// ProfileDirFor returns the isolated directory path for profileID after strict validation.
func (p *HeadlessBrowserPool) ProfileDirFor(profileID string) (string, error) {
	safeID, err := ValidateProfileID(profileID)
	if err != nil {
		return "", err
	}
	return filepath.Join(p.profilesRoot, safeID), nil
}

// ExecuteAction runs a single headless action serialized per profileID.
func (p *HeadlessBrowserPool) ExecuteAction(
	ctx context.Context,
	profileID string,
	req BrowserActionRequest,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	lease, err := p.acquireLease(profileID)
	if err != nil {
		return DriverOutput{}, err
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.lastUsed = p.clock()
	return p.driver.ExecuteAction(ctx, req, "", lease.profileDir, true, resolvedSecret, hasSecret)
}

// ExecuteBatch runs a multi-step headless batch serialized per profileID.
func (p *HeadlessBrowserPool) ExecuteBatch(
	ctx context.Context,
	profileID string,
	steps []BrowserActionRequest,
	bail bool,
	expectURL *string,
	resolvedSecrets map[int]string,
) ([]DriverBatchStepOutput, error) {
	lease, err := p.acquireLease(profileID)
	if err != nil {
		return nil, err
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.lastUsed = p.clock()
	return p.driver.ExecuteBatch(ctx, steps, bail, expectURL, "", lease.profileDir, true, resolvedSecrets)
}

// ExecuteSnapshot runs a headless snapshot serialized per profileID.
func (p *HeadlessBrowserPool) ExecuteSnapshot(
	ctx context.Context,
	profileID string,
	delta, interactiveOnly, compact bool,
	selector *string,
) (DriverOutput, error) {
	lease, err := p.acquireLease(profileID)
	if err != nil {
		return DriverOutput{}, err
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.lastUsed = p.clock()
	return p.driver.ExecuteSnapshot(ctx, "", lease.profileDir, true, delta, interactiveOnly, compact, selector)
}

// ReleaseProfile evicts the in-memory lease for profileID.
func (p *HeadlessBrowserPool) ReleaseProfile(profileID string) error {
	safeID, err := ValidateProfileID(profileID)
	if err != nil {
		return err
	}
	p.mu.Lock()
	delete(p.leases, safeID)
	p.mu.Unlock()
	return nil
}

// Close releases all leases and terminates underlying driver subprocesses.
func (p *HeadlessBrowserPool) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	clear(p.leases)
	p.mu.Unlock()
	return p.driver.Close(ctx)
}

func (p *HeadlessBrowserPool) acquireLease(profileID string) (*profileLease, error) {
	safeID, err := ValidateProfileID(profileID)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errno.BrowserDriverError.WithMessage("Headless browser pool is closed.")
	}
	if existing, ok := p.leases[safeID]; ok {
		existing.lastUsed = p.clock()
		p.mu.Unlock()
		return existing, nil
	}
	p.evictStaleLocked()
	if len(p.leases) >= p.maxProfiles {
		p.evictOldestLocked()
	}
	p.mu.Unlock()

	profileDir := filepath.Join(p.profilesRoot, safeID)
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Create headless profile directory: %v", err))
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errno.BrowserDriverError.WithMessage("Headless browser pool is closed.")
	}
	if existing, ok := p.leases[safeID]; ok {
		existing.lastUsed = p.clock()
		return existing, nil
	}
	lease := &profileLease{
		profileID:  safeID,
		profileDir: profileDir,
		lastUsed:   p.clock(),
	}
	p.leases[safeID] = lease
	return lease, nil
}

func (p *HeadlessBrowserPool) evictStaleLocked() {
	now := p.clock()
	for id, lease := range p.leases {
		if now.Sub(lease.lastUsed) >= p.idleTTL && lease.mu.TryLock() {
			lease.mu.Unlock()
			delete(p.leases, id)
		}
	}
}

func (p *HeadlessBrowserPool) evictOldestLocked() {
	var oldestID string
	var oldestTime time.Time
	for id, lease := range p.leases {
		if !lease.mu.TryLock() {
			continue
		}
		lease.mu.Unlock()
		if oldestID == "" || lease.lastUsed.Before(oldestTime) {
			oldestID = id
			oldestTime = lease.lastUsed
		}
	}
	if oldestID != "" {
		delete(p.leases, oldestID)
	}
}
