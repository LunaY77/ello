package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
)

const (
	defaultWatchPollMinInterval  = 15 * time.Second
	defaultWatchPollMaxInterval  = 60 * time.Second
	defaultWatchPollIdleCheck    = 5 * time.Second
	defaultWebhookFreshThreshold = 2 * time.Minute
)

// WatchPollerConfig configures on-demand conditional ETag polling for active
// GitHub external_event waits in event_waits when no recent webhook push is active.
type WatchPollerConfig struct {
	Host            string
	AuthMode        AuthMode
	AccountBinding  *AccountBinding
	Secrets         core.SecretStore
	SecretRef       *string
	AppID           string
	InstallationID  string
	IsLocalFallback bool
	OnEvent         EventCallback

	MinInterval          time.Duration
	MaxInterval          time.Duration
	IdleCheckInterval    time.Duration
	WebhookFreshDuration time.Duration
	Clock                func() time.Time
}

type watchTargetKey struct {
	host    string
	subject string
}

type watchTargetState struct {
	interval   time.Duration
	nextPollAt time.Time
}

type watchFilterPayload struct {
	Host    string `json:"host"`
	Subject string `json:"subject"`
}

// WatchPoller executes conditional If-None-Match (ETag 304) polling strictly on
// demand when active github.* event_waits exist and no active webhook delivery
// has recently updated the target pull request.
//
// Resource & rate-limit invariants:
//   - When zero active github.* event_waits exist in SQLite, PollOnce performs
//     ZERO token lookups and ZERO outbound HTTP/gh requests.
//   - Unchanged pull requests double their per-target poll interval up to
//     MaxInterval and reuse HTTPClient's ETag cache so 304 Not Modified
//     responses consume zero GitHub core rate-limit points.
type WatchPoller struct {
	svc *Service
	cfg WatchPollerConfig

	mu      sync.Mutex
	targets map[watchTargetKey]*watchTargetState
	wakeCh  chan struct{}
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	running bool
}

// NewWatchPoller constructs a WatchPoller bound to svc.
func NewWatchPoller(svc *Service, cfg WatchPollerConfig) *WatchPoller {
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = defaultWatchPollMinInterval
	}
	if cfg.MaxInterval < cfg.MinInterval {
		cfg.MaxInterval = max(cfg.MinInterval, defaultWatchPollMaxInterval)
	}
	if cfg.IdleCheckInterval <= 0 {
		cfg.IdleCheckInterval = min(cfg.MinInterval, defaultWatchPollIdleCheck)
	}
	if cfg.WebhookFreshDuration <= 0 {
		cfg.WebhookFreshDuration = defaultWebhookFreshThreshold
	}
	if cfg.Clock == nil {
		if svc != nil && svc.db != nil {
			cfg.Clock = svc.db.Now
		} else {
			cfg.Clock = func() time.Time { return time.Now().UTC() }
		}
	}
	return &WatchPoller{
		svc:     svc,
		cfg:     cfg,
		targets: make(map[watchTargetKey]*watchTargetState),
		wakeCh:  make(chan struct{}, 1),
	}
}

// Start launches the background polling goroutine until ctx cancels or Stop is called.
func (p *WatchPoller) Start(ctx context.Context) {
	if p == nil || p.svc == nil {
		return
	}
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.running = true
	p.wg.Add(1)
	p.mu.Unlock()

	p.svc.registerPoller(p)
	gopool.CtxGo(loopCtx, func() {
		defer func() {
			p.svc.unregisterPoller(p)
			p.wg.Done()
		}()
		p.loop(loopCtx)
	})
}

// Stop cancels the background polling goroutine and waits for clean exit.
func (p *WatchPoller) Stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.running = false
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	p.wg.Wait()
}

// Wake nudges the poller loop immediately after a new watch-pr is registered.
func (p *WatchPoller) Wake() {
	if p == nil {
		return
	}
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

func (p *WatchPoller) loop(ctx context.Context) {
	waitDur := p.cfg.IdleCheckInterval
	for {
		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		waitDur = p.PollOnce(ctx)
	}
}

// PollOnce inspects active github.* event_waits and polls due pull requests when
// no recent webhook push was observed, returning the recommended delay until
// the next check.
func (p *WatchPoller) PollOnce(ctx context.Context) time.Duration {
	if p == nil || p.svc == nil || p.svc.db == nil {
		return defaultWatchPollIdleCheck
	}
	armedTargets, err := p.loadArmedWatchTargets(ctx)
	if err != nil || len(armedTargets) == 0 {
		p.pruneTargets(nil)
		return p.cfg.IdleCheckInterval
	}
	p.pruneTargets(armedTargets)

	now := p.cfg.Clock()
	nextDelay := p.cfg.MaxInterval
	for key := range armedTargets {
		if ctx.Err() != nil {
			return p.cfg.IdleCheckInterval
		}
		if p.cfg.IsLocalFallback && p.svc.hasActiveConnectorPollerForHost(key.host) {
			continue
		}
		if p.svc.HasRecentWebhook(key.host, key.subject, now, p.cfg.WebhookFreshDuration) {
			continue
		}
		due, remaining := p.targetDue(key, now)
		if !due {
			if remaining < nextDelay {
				nextDelay = remaining
			}
			continue
		}
		changed, pollErr := p.pollTarget(ctx, key, now)
		delay := p.recordPollOutcome(key, now, changed && pollErr == nil)
		if delay < nextDelay {
			nextDelay = delay
		}
	}
	if nextDelay <= 0 {
		nextDelay = p.cfg.MinInterval
	}
	return min(nextDelay, p.cfg.MaxInterval)
}

func (p *WatchPoller) loadArmedWatchTargets(ctx context.Context) (map[watchTargetKey]struct{}, error) {
	w := p.svc.db.ReaderQuery.EventWait
	rows, err := w.WithContext(ctx).
		Where(w.State.Eq("active"), w.WaitKind.Eq("external_event"), w.MatchRefID.Like("github.%")).
		Find()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return map[watchTargetKey]struct{}{}, nil
	}
	filterHost := strings.ToLower(strings.TrimSpace(p.cfg.Host))
	targets := make(map[watchTargetKey]struct{}, len(rows))
	for _, row := range rows {
		var fp watchFilterPayload
		if uErr := json.Unmarshal([]byte(row.EventFilterJSON), &fp); uErr != nil {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(fp.Host))
		if host == "" {
			host = "github.com"
		}
		if filterHost != "" && host != filterHost {
			continue
		}
		subj := strings.TrimSpace(fp.Subject)
		if subj == "" {
			continue
		}
		targets[watchTargetKey{host: host, subject: subj}] = struct{}{}
	}
	return targets, nil
}

func (p *WatchPoller) pruneTargets(active map[watchTargetKey]struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(active) == 0 {
		clear(p.targets)
		return
	}
	for k := range p.targets {
		if _, ok := active[k]; !ok {
			delete(p.targets, k)
		}
	}
}

func (p *WatchPoller) targetDue(key watchTargetKey, now time.Time) (bool, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.targets[key]
	if !ok || !now.Before(st.nextPollAt) {
		return true, 0
	}
	return false, st.nextPollAt.Sub(now)
}

func (p *WatchPoller) recordPollOutcome(key watchTargetKey, now time.Time, changed bool) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.targets[key]
	if !ok {
		st = &watchTargetState{interval: p.cfg.MinInterval}
		p.targets[key] = st
	} else if changed {
		st.interval = p.cfg.MinInterval
	} else {
		st.interval = min(st.interval*2, p.cfg.MaxInterval)
		if st.interval < p.cfg.MinInterval {
			st.interval = p.cfg.MinInterval
		}
	}
	st.nextPollAt = now.Add(st.interval)
	return st.interval
}

func (p *WatchPoller) pollTarget(ctx context.Context, key watchTargetKey, now time.Time) (bool, error) {
	parsed, err := ParseGitHubRef(key.subject, key.host, "pr")
	if err != nil {
		return false, err
	}
	prevSnap, hadPrev, err := p.loadExistingSnapshot(ctx, parsed)
	if err != nil {
		return false, err
	}

	res, err := p.svc.ViewPRWithOptions(ctx, ViewPROptions{
		Ref:            key.subject,
		DefaultHost:    key.host,
		BypassCache:    false,
		AuthMode:       p.cfg.AuthMode,
		AccountBinding: p.cfg.AccountBinding,
		Secrets:        p.cfg.Secrets,
		SecretRef:      p.cfg.SecretRef,
		AppID:          p.cfg.AppID,
		InstallationID: p.cfg.InstallationID,
	})
	if err != nil {
		slog.DebugContext(ctx, "github watch-pr poll skipped", "subject", key.subject, "host", key.host, "err", err)
		return false, err
	}

	events := synthesizePolledPREvents(parsed, prevSnap, hadPrev, res.Snapshot, now)
	if len(events) == 0 {
		return snapshotMateriallyChanged(prevSnap, hadPrev, res.Snapshot), nil
	}
	events = p.svc.EnrichEventsForWakeup(ctx, events, EnrichWakeupOptions{
		AuthMode:       p.cfg.AuthMode,
		AccountBinding: p.cfg.AccountBinding,
		Secrets:        p.cfg.Secrets,
		SecretRef:      p.cfg.SecretRef,
		AppID:          p.cfg.AppID,
		InstallationID: p.cfg.InstallationID,
	})
	if p.cfg.OnEvent != nil {
		for _, ev := range events {
			if evErr := p.cfg.OnEvent(ctx, ev); evErr != nil {
				slog.WarnContext(ctx, "github watch-pr poll event callback failed", "event", ev.EventType, "subject", ev.Subject, "err", evErr)
			}
		}
	}
	return true, nil
}

func (p *WatchPoller) loadExistingSnapshot(ctx context.Context, parsed ParsedGitHubRef) (*model.GitHubObjectSnapshot, bool, error) {
	g := p.svc.db.ReaderQuery.GitHubObjectSnapshot
	row, err := g.WithContext(ctx).
		Where(
			g.Host.Eq(strings.ToLower(parsed.Host)),
			g.Owner.Eq(parsed.Owner),
			g.Repo.Eq(parsed.Repo),
			g.Kind.Eq("pr"),
			g.Number.Eq(parsed.Number),
		).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return row, true, nil
}

func snapshotMateriallyChanged(prev *model.GitHubObjectSnapshot, hadPrev bool, cur LinkSnapshotView) bool {
	if !hadPrev || prev == nil {
		return true
	}
	return prev.State != cur.State ||
		prev.Mergeable != cur.Mergeable ||
		prev.CIStatus != cur.CIStatus ||
		prev.UnresolvedThreads != cur.UnresolvedThreads ||
		core.DerefString(prev.HeadSHA) != core.DerefString(cur.HeadSHA)
}

func synthesizePolledPREvents(
	parsed ParsedGitHubRef,
	prev *model.GitHubObjectSnapshot,
	hadPrev bool,
	cur LinkSnapshotView,
	now time.Time,
) []NormalizedEvent {
	subject := fmt.Sprintf("%s/%s#%d", parsed.Owner, parsed.Repo, parsed.Number)
	occurredISO := dal.FormatISO(now.UTC())
	headSHA := core.DerefString(cur.HeadSHA)
	prevHeadSHA := ""
	if hadPrev && prev != nil {
		prevHeadSHA = core.DerefString(prev.HeadSHA)
	}

	makeEvent := func(eventType, stateKey string) NormalizedEvent {
		deliv := fmt.Sprintf("poll:%s:%s:%s:%s", subject, eventType, stateKey, headSHA)
		return NormalizedEvent{
			EventType:         eventType,
			Host:              cur.Host,
			Owner:             cur.Owner,
			Repo:              cur.Repo,
			Number:            cur.Number,
			Subject:           subject,
			DeliveryID:        deliv,
			StateKey:          stateKey,
			ActorLevel:        GitHubActorSystem,
			Title:             cur.Title,
			URL:               cur.URL,
			BaseBranch:        cur.BaseBranch,
			HeadSHA:           cur.HeadSHA,
			OccurredAt:        occurredISO,
			Source:            "polling",
			UntrustedBoundary: true,
			Extra: map[string]string{
				"state":              cur.State,
				"mergeable":          cur.Mergeable,
				"ci_status":          cur.CIStatus,
				"ci_summary":         cur.CISummary,
				"unresolved_threads": fmt.Sprintf("%d", cur.UnresolvedThreads),
			},
		}
	}

	events := make([]NormalizedEvent, 0, 2)
	switch cur.State {
	case "merged":
		if !hadPrev || prev.State != "merged" {
			events = append(events, makeEvent("github.pr_merged", "merged"))
			return events
		}
	case "closed":
		if !hadPrev || prev.State != "closed" {
			events = append(events, makeEvent("github.pr_closed", "closed"))
			return events
		}
	}

	if cur.Mergeable == "conflicted" && (!hadPrev || prev.Mergeable != "conflicted") {
		events = append(events, makeEvent("github.pr_conflicted", "conflicted"))
	}
	if cur.UnresolvedThreads > 0 && (!hadPrev || cur.UnresolvedThreads > prev.UnresolvedThreads) {
		events = append(events, makeEvent("github.pr_review_submitted", fmt.Sprintf("changes_requested:%d", cur.UnresolvedThreads)))
	}
	headChanged := hadPrev && headSHA != "" && headSHA != prevHeadSHA
	switch cur.CIStatus {
	case "passed":
		if !hadPrev || prev.CIStatus != "passed" || headChanged {
			events = append(events, makeEvent("github.ci_passed", "ci_passed:"+headSHA))
		}
	case "failed":
		if !hadPrev || prev.CIStatus != "failed" || headChanged {
			events = append(events, makeEvent("github.ci_failed", "ci_failed:"+headSHA))
		}
	}
	return events
}
