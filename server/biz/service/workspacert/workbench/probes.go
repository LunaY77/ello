package workbench

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/pty"
)

// maxProbeAccBytes caps the accumulated probe output buffer at 256 KiB so
// high-volume dev-server logs over a 300s probe window cannot exhaust memory.
const maxProbeAccBytes = 256 * 1024

// boundedTailBuffer retains at most the most recent maxBytes of probe output.
type boundedTailBuffer struct {
	maxBytes int
	buf      []byte
}

func newBoundedTailBuffer(maxBytes int) *boundedTailBuffer {
	if maxBytes <= 0 {
		maxBytes = maxProbeAccBytes
	}
	return &boundedTailBuffer{maxBytes: maxBytes}
}

func (b *boundedTailBuffer) write(p []byte) {
	if len(p) == 0 {
		return
	}
	if len(p) >= b.maxBytes {
		b.buf = append(b.buf[:0], p[len(p)-b.maxBytes:]...)
		return
	}
	if len(b.buf)+len(p) <= b.maxBytes {
		b.buf = append(b.buf, p...)
		return
	}
	drop := len(b.buf) + len(p) - b.maxBytes
	copy(b.buf, b.buf[drop:])
	b.buf = append(b.buf[:len(b.buf)-drop], p...)
}

func (b *boundedTailBuffer) length() int {
	return len(b.buf)
}

func (b *boundedTailBuffer) bytes() []byte {
	return b.buf
}

type probeOutcome struct {
	readyMS        int64
	port           *int
	httpStatus     *int
	matchedPattern *string
}

type exitProbeOutcome struct {
	readyMS        int64
	exitCode       int
	matchedPattern *string
	tailOutput     string
}

type probeState struct {
	waitPort    *int
	waitHTTPURL string
	waitPattern *regexp.Regexp
	portReady   bool
	httpReady   bool
	patReady    bool
	httpStatus  *int
	matchedPat  *string
	acc         *boundedTailBuffer
}

func (p *probeState) isReady() bool {
	return p.portReady && p.httpReady && p.patReady
}

func (p *probeState) evaluate(ctx context.Context, svc *Service) {
	if !p.patReady && p.waitPattern != nil && p.acc.length() > 0 {
		if m := matchOutputPattern(p.acc.bytes(), p.waitPattern); m != "" {
			p.patReady = true
			p.matchedPat = &m
		}
	}
	if !p.portReady && p.waitPort != nil {
		p.portReady = probeLoopbackTCP(ctx, *p.waitPort)
	}
	if p.portReady && !p.httpReady && p.waitHTTPURL != "" {
		if st, ok := svc.probeHTTPEndpoint(ctx, p.waitHTTPURL); ok {
			p.httpStatus = &st
			p.httpReady = true
		}
	}
}

func (s *Service) waitForProbes(
	ctx context.Context,
	terminalID string,
	waitPort *int,
	waitHTTPURL string,
	waitPattern *regexp.Regexp,
	timeout time.Duration,
) (probeOutcome, error) {
	if waitPort == nil && waitHTTPURL == "" && waitPattern == nil {
		return probeOutcome{}, nil
	}
	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil {
		return probeOutcome{}, err
	}
	sub := term.Subscribe()
	defer sub.Cancel()

	start := time.Now()
	deadline := start.Add(timeout)
	ps := &probeState{
		waitPort:    waitPort,
		waitHTTPURL: waitHTTPURL,
		waitPattern: waitPattern,
		portReady:   waitPort == nil,
		httpReady:   waitHTTPURL == "",
		patReady:    waitPattern == nil,
		acc:         newBoundedTailBuffer(maxProbeAccBytes),
	}
	ps.acc.write(sub.Replay)

	ticker := time.NewTicker(s.probeInterval)
	defer ticker.Stop()

	for {
		exited, exitCode := drainProbeEvents(sub.Events, ps.acc)
		ps.evaluate(ctx, s)
		if ps.isReady() {
			return probeOutcome{
				readyMS:        max(int64(0), time.Since(start).Milliseconds()),
				port:           waitPort,
				httpStatus:     ps.httpStatus,
				matchedPattern: ps.matchedPat,
			}, nil
		}
		if exited || term.Status() == "exited" {
			return probeOutcome{}, s.buildProbeExitErr(term, terminalID, exitCode, ps.acc.bytes())
		}
		if time.Now().After(deadline) {
			return probeOutcome{}, s.probeTimeoutErr(terminalID, timeout, ps.acc.bytes(), term.RingBuffer())
		}
		if err := s.waitProbeNextTick(ctx, term, terminalID, sub.Events, ticker.C, ps.acc); err != nil {
			return probeOutcome{}, err
		}
	}
}

func (s *Service) buildProbeExitErr(term *wsterm.ManagedTerminal, terminalID string, fallbackCode int, acc []byte) error {
	code := fallbackCode
	if c, ok := term.ExitCode(); ok {
		code = c
	}
	return s.prematureExitErr(terminalID, code, acc, term.RingBuffer())
}

func (s *Service) waitProbeNextTick(
	ctx context.Context,
	term *wsterm.ManagedTerminal,
	terminalID string,
	events <-chan pty.StreamEvent,
	tick <-chan time.Time,
	acc *boundedTailBuffer,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ev, ok := <-events:
		if !ok {
			if c, ex := term.ExitCode(); ex {
				return s.prematureExitErr(terminalID, c, acc.bytes(), term.RingBuffer())
			}
			return nil
		}
		if ev.Exited {
			return s.prematureExitErr(terminalID, ev.ExitCode, acc.bytes(), term.RingBuffer())
		}
		if len(ev.Output) > 0 {
			acc.write(ev.Output)
		}
		return nil
	case <-tick:
		return nil
	}
}

func drainProbeEvents(ch <-chan pty.StreamEvent, acc *boundedTailBuffer) (bool, int) {
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return false, 0
			}
			if ev.Exited {
				return true, ev.ExitCode
			}
			if len(ev.Output) > 0 {
				acc.write(ev.Output)
			}
		default:
			return false, 0
		}
	}
}

func matchOutputPattern(raw []byte, re *regexp.Regexp) string {
	clean := ansi.Strip(string(raw))
	return re.FindString(clean)
}

func probeLoopbackTCP(ctx context.Context, port int) bool {
	dialer := net.Dialer{Timeout: 400 * time.Millisecond}
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

// validateLoopbackProbeURL restricts readiness HTTP probes strictly to loopback
// targets (127.0.0.0/8, ::1, localhost) with no userinfo or fragments so
// wait_http cannot be abused for LAN/IMDS/external SSRF.
func validateLoopbackProbeURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return errno.ValidationError.WithMessage("Invalid wait_http URL.")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errno.ValidationError.WithMessage("wait_http URL must use http:// or https://.")
	}
	if u.User != nil || u.Fragment != "" || u.Host == "" {
		return errno.ValidationError.WithMessage("wait_http URL must not contain userinfo or fragments.")
	}
	if !netguard.IsLoopbackHost(u.Hostname()) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("wait_http target host %q is forbidden; readiness probes are restricted to loopback hosts.", u.Hostname()),
		)
	}
	return nil
}

func (s *Service) probeHTTPEndpoint(ctx context.Context, targetURL string) (int, bool) {
	if err := validateLoopbackProbeURL(targetURL); err != nil {
		return 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, false
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, false
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return resp.StatusCode, true
	}
	return 0, false
}

func (s *Service) prematureExitErr(terminalID string, exitCode int, acc []byte, ring *pty.ByteRingBuffer) error {
	raw := acc
	if len(raw) == 0 && ring != nil {
		raw = ring.Snapshot(true)
	}
	tail := extractTailLines(raw, s.redactor, MaxTailErrorLines)
	return errno.WorkbenchProbeFailed.WithMessage(
		fmt.Sprintf("Process exited prematurely (exit_code=%d) before readiness probe succeeded.", exitCode),
	).WithDetails(map[string]string{
		"terminal_id": terminalID,
		"exit_code":   strconv.Itoa(exitCode),
		"tail_output": strings.Join(tail, "\n"),
	})
}

func (s *Service) probeTimeoutErr(terminalID string, timeout time.Duration, acc []byte, ring *pty.ByteRingBuffer) error {
	raw := acc
	if ring != nil {
		if snap := ring.Snapshot(true); len(snap) > 0 {
			raw = snap
		}
	}
	tail := extractTailLines(raw, s.redactor, MaxTailErrorLines)
	return errno.WorkbenchProbeFailed.WithMessage(
		fmt.Sprintf("Readiness probe timed out after %.1fs.", timeout.Seconds()),
	).WithDetails(map[string]string{
		"terminal_id": terminalID,
		"tail_output": strings.Join(tail, "\n"),
	})
}

func extractTailLines(raw []byte, redactor *eventbus.SecretRedactor, limit int) []string {
	cleaned := ansi.Strip(string(raw))
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	if redactor != nil {
		cleaned = redactor.Redact(cleaned)
	}
	var lines []string
	for _, l := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimRight(l, " \t")
		if strings.TrimSpace(trimmed) != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

// waitForTerminalExit waits until terminalID exits naturally (or timeout /
// context cancellation), draining output through the PTY ring buffer and
// returning the process exit code alongside ANSI-stripped, redacted tail_output.
func (s *Service) waitForTerminalExit(
	ctx context.Context,
	terminalID string,
	waitPattern *regexp.Regexp,
	timeout time.Duration,
	tailLines int,
) (exitProbeOutcome, error) {
	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil {
		return exitProbeOutcome{}, err
	}
	sub := term.Subscribe()
	defer sub.Cancel()

	start := time.Now()
	deadline := start.Add(timeout)
	acc := newBoundedTailBuffer(maxProbeAccBytes)
	acc.write(sub.Replay)

	var matchedPat *string
	checkPattern := func() {
		if matchedPat == nil && waitPattern != nil && acc.length() > 0 {
			if m := matchOutputPattern(acc.bytes(), waitPattern); m != "" {
				matchedPat = &m
			}
		}
	}

	ticker := time.NewTicker(s.probeInterval)
	defer ticker.Stop()

	for {
		exited, exitCode := drainProbeEvents(sub.Events, acc)
		checkPattern()
		if exited || term.Status() == "exited" {
			return s.finishExitWait(ctx, term, terminalID, start, deadline, exitCode, waitPattern, matchedPat, acc.bytes(), tailLines)
		}
		if time.Now().After(deadline) {
			return exitProbeOutcome{}, s.probeTimeoutErr(terminalID, timeout, acc.bytes(), term.RingBuffer())
		}
		select {
		case <-ctx.Done():
			return exitProbeOutcome{}, ctx.Err()
		case ev, ok := <-sub.Events:
			if !ok {
				code := 0
				if c, ex := term.ExitCode(); ex {
					code = c
				}
				return s.finishExitWait(ctx, term, terminalID, start, deadline, code, waitPattern, matchedPat, acc.bytes(), tailLines)
			}
			if len(ev.Output) > 0 {
				acc.write(ev.Output)
				checkPattern()
			}
			if ev.Exited {
				return s.finishExitWait(ctx, term, terminalID, start, deadline, ev.ExitCode, waitPattern, matchedPat, acc.bytes(), tailLines)
			}
		case <-ticker.C:
		}
	}
}

func (s *Service) finishExitWait(
	ctx context.Context,
	term *wsterm.ManagedTerminal,
	terminalID string,
	start, deadline time.Time,
	fallbackCode int,
	waitPattern *regexp.Regexp,
	matchedPat *string,
	accBytes []byte,
	tailLines int,
) (exitProbeOutcome, error) {
	// Wait briefly for superviseLoop to finish draining trailing PTY bytes into
	// the ring buffer and recording the final exit code.
	drainWait := min(2*time.Second, max(200*time.Millisecond, time.Until(deadline)))
	timer := time.NewTimer(drainWait)
	select {
	case <-term.Done():
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()

	code := fallbackCode
	if c, ok := term.ExitCode(); ok {
		code = c
	}
	raw := accBytes
	if ring := term.RingBuffer(); ring != nil {
		if snap := ring.Snapshot(true); len(snap) > 0 {
			raw = snap
		}
	}
	// Re-check waitPattern against the final drained buffer so trailing output
	// emitted immediately before exit is never missed.
	if waitPattern != nil && matchedPat == nil && len(raw) > 0 {
		if m := matchOutputPattern(raw, waitPattern); m != "" {
			matchedPat = &m
		}
	}
	tail := wsterm.FormatTailOutput(raw, tailLines, s.redactor)
	if waitPattern != nil && matchedPat == nil {
		return exitProbeOutcome{}, errno.WorkbenchProbeFailed.WithMessage(
			fmt.Sprintf("Process exited (exit_code=%d) without matching wait_pattern %q.", code, waitPattern.String()),
		).WithDetails(map[string]string{
			"terminal_id": terminalID,
			"exit_code":   strconv.Itoa(code),
			"tail_output": tail,
		})
	}
	return exitProbeOutcome{
		readyMS:        max(int64(0), time.Since(start).Milliseconds()),
		exitCode:       code,
		matchedPattern: matchedPat,
		tailOutput:     tail,
	}, nil
}
