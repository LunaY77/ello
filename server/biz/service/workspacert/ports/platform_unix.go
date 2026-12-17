//go:build !windows

package ports

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
)

var ssUsersRe = regexp.MustCompile(`"([^"]+)",pid=(\d+)`)

func isExitCodeOne(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 1
}

func scanPlatformListeningSockets(
	ctx context.Context,
	lsofBinary string,
	batchSize int,
	timeout time.Duration,
	pidToTerm map[int]*string,
) []RawListeningSocket {
	if len(pidToTerm) == 0 {
		return nil
	}
	if sockets, ok := scanUnixLsof(ctx, lsofBinary, batchSize, timeout, pidToTerm); ok {
		return sockets
	}
	return scanUnixSSFallback(ctx, timeout, pidToTerm)
}

func scanUnixLsof(
	ctx context.Context,
	lsofBinary string,
	batchSize int,
	timeout time.Duration,
	pidToTerm map[int]*string,
) ([]RawListeningSocket, bool) {
	exe, err := exec.LookPath(lsofBinary)
	if err != nil {
		return nil, false
	}
	pids := sortedPIDKeys(pidToTerm)
	var out []RawListeningSocket
	for _, batch := range chunkInts(pids, batchSize) {
		sockets, ok := runUnixLsofBatch(ctx, exe, batch, timeout)
		if !ok {
			return nil, false
		}
		out = append(out, sockets...)
	}
	return out, true
}

func runUnixLsofBatch(
	ctx context.Context,
	exe string,
	batch []int,
	timeout time.Duration,
) ([]RawListeningSocket, bool) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, exe, "-nP", "-iTCP", "-sTCP:LISTEN", "-a", "-p", joinIntCSV(batch), "-F", "pcn")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout

	guard, gErr := proc.NewTreeGuard()
	if gErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}
	if waitErr := cmd.Wait(); waitErr != nil && !isExitCodeOne(waitErr) {
		return nil, false
	}
	if strings.TrimSpace(stdout.String()) == "" {
		return nil, true
	}
	return ParseLsofOutput(stdout.String()), true
}

func scanUnixSSFallback(
	ctx context.Context,
	timeout time.Duration,
	pidToTerm map[int]*string,
) []RawListeningSocket {
	exe, err := exec.LookPath("ss")
	if err != nil {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, exe, "-ltnpH")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil
	}
	var out []RawListeningSocket
	for _, raw := range strings.Split(stdout.String(), "\n") {
		fields := strings.Fields(raw)
		if len(fields) < 6 {
			continue
		}
		host, port, ok := parseHostPortToken(fields[3])
		if !ok {
			continue
		}
		for _, m := range ssUsersRe.FindAllStringSubmatch(strings.Join(fields[5:], " "), -1) {
			pid, pErr := strconv.Atoi(m[2])
			if pErr != nil {
				continue
			}
			if _, owned := pidToTerm[pid]; !owned {
				continue
			}
			out = append(out, RawListeningSocket{
				PID:         pid,
				ProcessName: m[1],
				Host:        host,
				Port:        port,
			})
		}
	}
	return out
}
