//go:build windows

package workspacert

import (
	"context"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var winConsoleHelperNames = map[string]struct{}{
	"conhost.exe":     {},
	"openconsole.exe": {},
}

type winProcSnapshotEntry struct {
	pid  int
	ppid int
	name string
}

func snapshotWindowsProcesses() []winProcSnapshotEntry {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}
	out := make([]winProcSnapshotEntry, 0, 128)
	for {
		out = append(out, winProcSnapshotEntry{
			pid:  int(entry.ProcessID),
			ppid: int(entry.ParentProcessID),
			name: windows.UTF16ToString(entry.ExeFile[:]),
		})
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out
}

func collectProcessMetadata(_ context.Context, shellPID int) TerminalProcessMetadata {
	meta := TerminalProcessMetadata{
		ShellPID: shellPID,
		PGID:     shellPID,
	}
	if shellPID <= 1 {
		return meta
	}
	procs := snapshotWindowsProcesses()
	if len(procs) == 0 {
		return meta
	}
	byParent := make(map[int][]winProcSnapshotEntry, 64)
	for _, p := range procs {
		byParent[p.ppid] = append(byParent[p.ppid], p)
	}

	// BFS descendants of shellPID, skipping Windows ConPTY helper processes.
	queue := []int{shellPID}
	visited := map[int]struct{}{shellPID: {}}
	descendants := make([]winProcSnapshotEntry, 0, 4)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range byParent[cur] {
			if _, seen := visited[ch.pid]; seen {
				continue
			}
			visited[ch.pid] = struct{}{}
			if _, isHelper := winConsoleHelperNames[strings.ToLower(ch.name)]; isHelper {
				continue
			}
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
	meta.ForegroundProcess = &ForegroundProcessInfo{
		PID:     last.pid,
		Name:    last.name,
		Cmdline: last.name,
	}
	return meta
}

func collectDescendantPIDTree(_ context.Context, roots []RootPIDEntry) map[int]*string {
	pidMap := make(map[int]*string, len(roots)*2)
	if len(roots) == 0 {
		return pidMap
	}
	procs := snapshotWindowsProcesses()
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
