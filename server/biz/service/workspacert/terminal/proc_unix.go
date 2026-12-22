//go:build !windows

package terminal

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type unixProcEntry struct {
	pid     int
	ppid    int
	pgid    int
	tpgid   int
	name    string
	cmdline string
}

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

func snapshotUnixProcesses(ctx context.Context) []unixProcEntry {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "ps", "-eo", "pid=,ppid=,pgid=,tpgid=,args=")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil
	}
	return parseUnixPSOutput(out.String())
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
