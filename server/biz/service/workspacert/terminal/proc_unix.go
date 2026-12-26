//go:build !windows

package terminal

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// defaultUnixProcSnapshotTTL bounds how long a single POSIX process-table
	// snapshot is reused across concurrent terminal polls, list snapshots, and
	// port-attribution scans so N open terminals collapse to at most 1 ps call
	// per window.
	defaultUnixProcSnapshotTTL = 250 * time.Millisecond
	unixPSTimeout              = 2 * time.Second
)

type unixProcEntry struct {
	pid     int
	ppid    int
	pgid    int
	tpgid   int
	name    string
	cmdline string
}

// unixProcSnapshotCache coalesces concurrent POSIX process-table queries via
// singleflight and serves immutable snapshots within a short TTL. Callers MUST
// treat returned slices as read-only.
type unixProcSnapshotCache struct {
	ttl   time.Duration
	now   func() time.Time
	fetch func(context.Context) ([]unixProcEntry, error)

	mu         sync.RWMutex
	cached     []unixProcEntry
	capturedAt time.Time
	hasCached  bool

	flight singleflight.Group
}

func newUnixProcSnapshotCache(
	ttl time.Duration,
	now func() time.Time,
	fetch func(context.Context) ([]unixProcEntry, error),
) *unixProcSnapshotCache {
	if now == nil {
		now = time.Now
	}
	return &unixProcSnapshotCache{
		ttl:   ttl,
		now:   now,
		fetch: fetch,
	}
}

func (c *unixProcSnapshotCache) loadFresh() ([]unixProcEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.hasCached || c.ttl <= 0 {
		return nil, false
	}
	age := c.now().Sub(c.capturedAt)
	if age < 0 || age >= c.ttl {
		return nil, false
	}
	return c.cached, true
}

// get returns a cached POSIX process snapshot when fresh, or coalesces
// concurrent misses into one in-flight fetch. Caller cancellation unblocks the
// cancelled caller immediately without aborting the shared fetch for siblings;
// fetch errors are never cached.
func (c *unixProcSnapshotCache) get(ctx context.Context) []unixProcEntry {
	if ctx.Err() != nil {
		return nil
	}
	if entries, ok := c.loadFresh(); ok {
		return entries
	}
	ch := c.flight.DoChan("snapshot", func() (any, error) {
		if entries, ok := c.loadFresh(); ok {
			return entries, nil
		}
		// Detach single-caller cancellation so one closing terminal cannot abort
		// a shared ps snapshot needed by sibling callers; fetch applies its own
		// bounded timeout.
		entries, err := c.fetch(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.cached = entries
		c.capturedAt = c.now()
		c.hasCached = true
		c.mu.Unlock()
		return entries, nil
	})
	select {
	case <-ctx.Done():
		return nil
	case res := <-ch:
		if res.Err != nil {
			return nil
		}
		entries, _ := res.Val.([]unixProcEntry)
		return entries
	}
}

var defaultUnixProcCache = newUnixProcSnapshotCache(
	defaultUnixProcSnapshotTTL,
	time.Now,
	execUnixPSSnapshot,
)

// parseUnixPSOutput parses `ps -eo pid=,ppid=,pgid=,tpgid=,args=` output.
// Placing the variable-width args column strictly last prevents macOS paths
// with spaces (e.g. "/Applications/Google Chrome.app/...") from shifting
// numeric columns or corrupting command metadata.
func parseUnixPSOutput(rawOutput string) []unixProcEntry {
	lines := strings.Split(rawOutput, "\n")
	entries := make([]unixProcEntry, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		pid, rest, ok := cutNextInt(line)
		if !ok || pid <= 0 {
			continue
		}
		ppid, rest, ok := cutNextInt(rest)
		if !ok {
			continue
		}
		pgid, rest, ok := cutNextInt(rest)
		if !ok {
			continue
		}
		tpgid, rest, ok := cutNextInt(rest)
		if !ok {
			continue
		}
		cmdline := strings.TrimSpace(rest)
		if len(cmdline) > 512 {
			cmdline = cmdline[:512]
		}
		name := extractUnixProcName(cmdline)
		entries = append(entries, unixProcEntry{
			pid:     pid,
			ppid:    ppid,
			pgid:    pgid,
			tpgid:   tpgid,
			name:    name,
			cmdline: cmdline,
		})
	}
	return entries
}

func cutNextInt(s string) (val int, rest string, ok bool) {
	trimmed := strings.TrimLeft(s, " \t")
	if trimmed == "" {
		return 0, "", false
	}
	idx := strings.IndexAny(trimmed, " \t")
	token := trimmed
	if idx >= 0 {
		token = trimmed[:idx]
		rest = trimmed[idx:]
	}
	v, err := strconv.Atoi(token)
	if err != nil {
		return 0, "", false
	}
	return v, rest, true
}

func extractUnixProcName(cmdline string) string {
	if cmdline == "" {
		return ""
	}
	// Handle macOS application bundle paths containing spaces (e.g.
	// "/Applications/Visual Studio Code.app/Contents/MacOS/Electron --flag").
	if strings.HasPrefix(cmdline, "/") {
		if idx := strings.Index(cmdline, ".app/Contents/MacOS/"); idx >= 0 {
			tail := cmdline[idx+len(".app/Contents/MacOS/"):]
			if sp := strings.IndexAny(tail, " \t"); sp >= 0 {
				return tail[:sp]
			}
			return tail
		}
	}
	first := cmdline
	if sp := strings.IndexAny(cmdline, " \t"); sp >= 0 {
		first = cmdline[:sp]
	}
	return filepath.Base(first)
}

func execUnixPSSnapshot(ctx context.Context) ([]unixProcEntry, error) {
	runCtx, cancel := context.WithTimeout(ctx, unixPSTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "ps", "-eo", "pid=,ppid=,pgid=,tpgid=,args=")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return parseUnixPSOutput(out.String()), nil
}

// snapshotUnixProcesses returns a shared, read-only POSIX process-table
// snapshot served through defaultUnixProcCache (short TTL + singleflight).
func snapshotUnixProcesses(ctx context.Context) []unixProcEntry {
	return defaultUnixProcCache.get(ctx)
}

// CollectProcessMetadata inspects the live POSIX process tree rooted at shellPID.
// Background jobs (whose pgid differs from the terminal's foreground tpgid) are
// counted in ActiveProcessCount but are not misclassified as foreground processes.
func CollectProcessMetadata(ctx context.Context, shellPID int) ProcessMetadata {
	meta := ProcessMetadata{
		ShellPID: shellPID,
		PGID:     shellPID,
	}
	if shellPID <= 1 {
		return meta
	}
	return buildUnixProcessMetadata(shellPID, snapshotUnixProcesses(ctx))
}

func buildUnixProcessMetadata(shellPID int, procs []unixProcEntry) ProcessMetadata {
	meta := ProcessMetadata{
		ShellPID: shellPID,
		PGID:     shellPID,
	}
	byParent := make(map[int][]unixProcEntry, 64)
	for _, p := range procs {
		if p.pid == shellPID && p.pgid > 0 {
			meta.PGID = p.pgid
		}
		byParent[p.ppid] = append(byParent[p.ppid], p)
	}
	queue := []int{shellPID}
	visited := map[int]struct{}{shellPID: {}}
	descendants := make([]unixProcEntry, 0, 4)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range byParent[cur] {
			if _, seen := visited[ch.pid]; seen {
				continue
			}
			visited[ch.pid] = struct{}{}
			descendants = append(descendants, ch)
			queue = append(queue, ch.pid)
		}
	}
	if len(descendants) == 0 {
		return meta
	}
	meta.ActiveProcessCount = len(descendants)

	// Select foreground descendants only: when the terminal reports a positive
	// foreground process group (tpgid > 0), a background job has pgid != tpgid.
	var fg *unixProcEntry
	for i := len(descendants) - 1; i >= 0; i-- {
		d := descendants[i]
		if d.tpgid > 0 && d.pgid > 0 && d.pgid != d.tpgid {
			continue
		}
		candidate := d
		fg = &candidate
		break
	}
	if fg == nil {
		return meta
	}
	meta.HasActiveForegroundProcess = true
	if fg.pgid > 0 {
		pgidVal := fg.pgid
		meta.ForegroundPGID = &pgidVal
	}
	meta.ForegroundProcess = &ForegroundProcessInfo{
		PID:     fg.pid,
		Name:    fg.name,
		Cmdline: fg.cmdline,
	}
	return meta
}

// CollectDescendantPIDTree expands each root PID into all live descendant PIDs,
// mapping each PID back to its owning terminal ID for port attribution.
func CollectDescendantPIDTree(ctx context.Context, roots []RootPIDEntry) map[int]*string {
	pidMap := make(map[int]*string, len(roots)*2)
	if len(roots) == 0 {
		return pidMap
	}
	procs := snapshotUnixProcesses(ctx)
	byParent := make(map[int][]int, 64)
	for _, p := range procs {
		byParent[p.ppid] = append(byParent[p.ppid], p.pid)
	}
	for _, r := range roots {
		if r.PID <= 0 {
			continue
		}
		if _, exists := pidMap[r.PID]; !exists {
			pidMap[r.PID] = r.TerminalID
		}
		queue := []int{r.PID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, childPID := range byParent[cur] {
				if _, seen := pidMap[childPID]; seen {
					continue
				}
				pidMap[childPID] = r.TerminalID
				queue = append(queue, childPID)
			}
		}
	}
	return pidMap
}
