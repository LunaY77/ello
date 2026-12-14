package pty_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/pty"
)

var grandchildPIDPattern = regexp.MustCompile(`GRANDCHILD_PID=(\d+)`)

// TestPoC4PTYHighThroughputAndGrandchildKill verifies PoC 4 part B:
// aymanbagabas/go-pty combined with Windows JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
// (POSIX PGID on Linux/macOS) streams high-throughput output without deadlock
// and kills both parent and spawned grandchild processes cleanly on Close.
func TestPoC4PTYHighThroughputAndGrandchildKill(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	var name string
	var args []string

	if runtime.GOOS == "windows" {
		// Launch PowerShell parent that spawns a real grandchild powershell
		// process, writes its PID to a file + PTY stdout, emits a burst of
		// 1,500 lines (~120KB) to stress ConPTY output buffering, and waits.
		script := "$gc = Start-Process -FilePath powershell.exe -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60' -PassThru -WindowStyle Hidden; " +
			"Set-Content -Path '" + pidFile + "' -Value $gc.Id; " +
			"Write-Output ('GRANDCHILD_PID=' + $gc.Id); " +
			"1..1500 | ForEach-Object { Write-Output ('BURST_LINE_' + $_ + '_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX') }; " +
			"Write-Output 'BURST_DONE'; " +
			"Start-Sleep -Seconds 60"
		name = "powershell.exe"
		args = []string{"-NoProfile", "-Command", script}
	} else {
		script := "sleep 60 & GC=$!; echo $GC > '" + pidFile + "'; echo GRANDCHILD_PID=$GC; " +
			"i=1; while [ $i -le 1500 ]; do echo BURST_LINE_${i}_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX; i=$((i+1)); done; " +
			"echo BURST_DONE; sleep 60"
		name = "sh"
		args = []string{"-c", script}
	}

	sess, err := pty.Start(120, 30, name, args...)
	if err != nil {
		t.Fatalf("pty.Start failed: %v", err)
	}
	defer func() {
		_ = sess.Close()
	}()
	parentPID := sess.PID()
	if parentPID <= 0 {
		t.Fatalf("invalid PTY parent PID: %d", parentPID)
	}

	// Stream PTY output concurrently so ConPTY buffers never stall.
	type readResult struct {
		bytesRead int
		burstDone bool
		gcPID     int
	}
	resCh := make(chan readResult, 1)
	go func() {
		var buf bytes.Buffer
		tmp := make([]byte, 8192)
		var gcPID int
		for {
			n, rErr := sess.Read(tmp)
			if n > 0 {
				buf.Write(tmp[:n])
				text := buf.String()
				if gcPID == 0 {
					if m := grandchildPIDPattern.FindStringSubmatch(text); len(m) == 2 {
						gcPID, _ = strconv.Atoi(m[1])
					}
				}
				if strings.Contains(text, "BURST_DONE") {
					resCh <- readResult{bytesRead: buf.Len(), burstDone: true, gcPID: gcPID}
					return
				}
			}
			if rErr != nil {
				resCh <- readResult{bytesRead: buf.Len(), burstDone: strings.Contains(buf.String(), "BURST_DONE"), gcPID: gcPID}
				return
			}
		}
	}()

	var res readResult
	select {
	case res = <-resCh:
	case <-time.After(25 * time.Second):
		t.Fatal("timed out waiting for high-throughput PTY burst (possible ConPTY deadlock)")
	}

	if !res.burstDone || res.bytesRead < 64*1024 {
		t.Fatalf("expected high-throughput burst >=64KB with BURST_DONE, got bytes=%d burstDone=%v", res.bytesRead, res.burstDone)
	}

	grandchildPID := res.gcPID
	if grandchildPID == 0 {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("read grandchild pid file: %v", err)
		}
		grandchildPID, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || grandchildPID <= 0 {
			t.Fatalf("invalid grandchild pid %q: %v", string(raw), err)
		}
	}

	if !proc.IsProcessAlive(grandchildPID) {
		t.Fatalf("expected grandchild pid %d to be alive before Close", grandchildPID)
	}

	// Close the PTY session and its Job Object / PGID guard.
	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close failed: %v", err)
	}
	_ = sess.Wait()

	// Poll process liveness until both parent and grandchild are completely gone.
	deadline := time.Now().Add(8 * time.Second)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		if !proc.IsProcessAlive(parentPID) && !proc.IsProcessAlive(grandchildPID) {
			return
		}
		<-ticker.C
	}
	t.Fatalf("orphan process remained alive after PTY Close: parent(%d)=%v grandchild(%d)=%v",
		parentPID, proc.IsProcessAlive(parentPID),
		grandchildPID, proc.IsProcessAlive(grandchildPID),
	)
}
