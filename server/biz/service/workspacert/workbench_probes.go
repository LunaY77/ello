package workspacert

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/pty"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)

type probeOutcome struct {
	readyMS        int64
	port           *int
	httpStatus     *int
	matchedPattern *string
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
	acc         bytes.Buffer
}

func (p *probeState) isReady() bool {
	return p.portReady && p.httpReady && p.patReady
}

func (p *probeState) evaluate(ctx context.Context, svc *WorkbenchService) {
	if !p.patReady && p.waitPattern != nil && p.acc.Len() > 0 {
		if m := matchOutputPattern(p.acc.Bytes(), p.waitPattern); m != "" {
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

func (s *WorkbenchService) waitForProbes(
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
	}
	ps.acc.Write(sub.Replay)

	ticker := time.NewTicker(s.probeInterval)
	defer ticker.Stop()

	for {
		exited, exitCode := drainProbeEvents(sub.Events, &ps.acc)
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
			return probeOutcome{}, s.buildProbeExitErr(term, terminalID, exitCode, ps.acc.Bytes())
		}
		if time.Now().After(deadline) {
			return probeOutcome{}, s.probeTimeoutErr(terminalID, timeout, ps.acc.Bytes(), term.RingBuffer())
		}
		if err := s.waitProbeNextTick(ctx, term, terminalID, sub.Events, ticker.C, &ps.acc); err != nil {
			return probeOutcome{}, err
		}
	}
}

func (s *WorkbenchService) buildProbeExitErr(term *ManagedTerminal, terminalID string, fallbackCode int, acc []byte) error {
	code := fallbackCode
	if c, ok := term.ExitCode(); ok {
		code = c
	}
	return s.prematureExitErr(terminalID, code, acc, term.RingBuffer())
}

func (s *WorkbenchService) waitProbeNextTick(
	ctx context.Context,
	term *ManagedTerminal,
	terminalID string,
	events <-chan pty.StreamEvent,
	tick <-chan time.Time,
	acc *bytes.Buffer,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ev, ok := <-events:
		if !ok {
			if c, ex := term.ExitCode(); ex {
				return s.prematureExitErr(terminalID, c, acc.Bytes(), term.RingBuffer())
			}
			return nil
		}
		if ev.Exited {
			return s.prematureExitErr(terminalID, ev.ExitCode, acc.Bytes(), term.RingBuffer())
		}
		if len(ev.Output) > 0 {
			acc.Write(ev.Output)
		}
		return nil
	case <-tick:
		return nil
	}
}

func drainProbeEvents(ch <-chan pty.StreamEvent, acc *bytes.Buffer) (bool, int) {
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
				acc.Write(ev.Output)
			}
		default:
			return false, 0
		}
	}
}

func matchOutputPattern(raw []byte, re *regexp.Regexp) string {
	clean := ansiEscapeRe.ReplaceAllString(string(raw), "")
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

func (s *WorkbenchService) probeHTTPEndpoint(ctx context.Context, targetURL string) (int, bool) {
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

func (s *WorkbenchService) prematureExitErr(terminalID string, exitCode int, acc []byte, ring *pty.ByteRingBuffer) error {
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

func (s *WorkbenchService) probeTimeoutErr(terminalID string, timeout time.Duration, acc []byte, ring *pty.ByteRingBuffer) error {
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
	cleaned := ansiEscapeRe.ReplaceAllString(string(raw), "")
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
