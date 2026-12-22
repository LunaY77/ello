//go:build windows

package terminal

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

// WindowsProcEntry captures one process entry from CreateToolhelp32Snapshot.
type WindowsProcEntry struct {
	PID  int
	PPID int
	Name string
}

// SnapshotWindowsProcesses enumerates active Windows processes via Toolhelp32.
func SnapshotWindowsProcesses() []WindowsProcEntry {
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
	out := make([]WindowsProcEntry, 0, 128)
	for {
		out = append(out, WindowsProcEntry{
			PID:  int(entry.ProcessID),
			PPID: int(entry.ParentProcessID),
			Name: windows.UTF16ToString(entry.ExeFile[:]),
		})
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out
}

// CollectProcessMetadata inspects the Windows process tree rooted at shellPID,
// ignoring ConPTY host helpers (conhost.exe / OpenConsole.exe).
func CollectProcessMetadata(_ context.Context, shellPID int) ProcessMetadata {
	meta := ProcessMetadata{
		ShellPID: shellPID,
		PGID:     shellPID,
	}
	if shellPID <= 1 {
		return meta
	}
	procs := SnapshotWindowsProcesses()
	if len(procs) == 0 {
		return meta
	}
	byParent := make(map[int][]WindowsProcEntry, 64)
	for _, p := range procs {
		byParent[p.PPID] = append(byParent[p.PPID], p)
	}

	queue := []int{shellPID}
	visited := map[int]struct{}{shellPID: {}}
	descendants := make([]WindowsProcEntry, 0, 4)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range byParent[cur] {
			if _, seen := visited[ch.PID]; seen {
				continue
			}
			visited[ch.PID] = struct{}{}
			if _, isHelper := winConsoleHelperNames[strings.ToLower(ch.Name)]; isHelper {
				continue
			}
			descendants = append(descendants, ch)
			queue = append(queue, ch.PID)
		}
	}
	if len(descendants) == 0 {
		return meta
	}
	last := descendants[len(descendants)-1]
	meta.HasActiveForegroundProcess = true
	meta.ActiveProcessCount = len(descendants)
	meta.ForegroundProcess = &ForegroundProcessInfo{
		PID:     last.PID,
		Name:    last.Name,
		Cmdline: last.Name,
	}
	return meta
}

// CollectDescendantPIDTree expands each root PID into all live descendant PIDs.
func CollectDescendantPIDTree(_ context.Context, roots []RootPIDEntry) map[int]*string {
	pidMap := make(map[int]*string, len(roots)*2)
	if len(roots) == 0 {
		return pidMap
	}
	procs := SnapshotWindowsProcesses()
	byParent := make(map[int][]int, 64)
	for _, p := range procs {
		byParent[p.PPID] = append(byParent[p.PPID], p.PID)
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
