//go:build !windows

package workspacert

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type unixProcEntry struct {
	pid     int
	ppid    int
	pgid    int
	name    string
	cmdline string
}

func snapshotUnixProcesses(ctx context.Context) []unixProcEntry {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "ps", "-eo", "pid=,ppid=,pgid=,comm=,args=")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil
	}
	lines := strings.Split(out.String(), "\n")
	entries := make([]unixProcEntry, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		ppid, e2 := strconv.Atoi(fields[1])
		pgid, e3 := strconv.Atoi(fields[2])
		if e1 != nil || e2 != nil || e3 != nil || pid <= 0 {
			continue
		}
		name := fields[3]
		cmdline := name
		if len(fields) >= 5 {
			cmdline = strings.Join(fields[4:], " ")
			if len(cmdline) > 512 {
				cmdline = cmdline[:512]
			}
		}
		entries = append(entries, unixProcEntry{
			pid:     pid,
			ppid:    ppid,
			pgid:    pgid,
			name:    name,
			cmdline: cmdline,
		})
	}
	return entries
}

func collectProcessMetadata(ctx context.Context, shellPID int) TerminalProcessMetadata {
	meta := TerminalProcessMetadata{
		ShellPID: shellPID,
		PGID:     shellPID,
	}
	if shellPID <= 1 {
		return meta
	}
	procs := snapshotUnixProcesses(ctx)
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
	last := descendants[len(descendants)-1]
	meta.HasActiveForegroundProcess = true
	meta.ActiveProcessCount = len(descendants)
	if last.pgid > 0 {
		fg := last.pgid
		meta.ForegroundPGID = &fg
	}
	meta.ForegroundProcess = &ForegroundProcessInfo{
		PID:     last.pid,
		Name:    last.name,
		Cmdline: last.cmdline,
	}
	return meta
}

func collectDescendantPIDTree(ctx context.Context, roots []RootPIDEntry) map[int]*string {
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
