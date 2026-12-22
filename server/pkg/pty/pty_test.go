package pty_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/pty"
)

var grandchildPIDPattern = regexp.MustCompile(`GRANDCHILD_PID=(\d+)`)

func sleepShellCmd() (string, []string) {
	if runtime.GOOS == "windows" {
		return "powershell.exe", []string{"-NoProfile", "-Command", "Start-Sleep -Seconds 30"}
	}
	return "sh", []string{"-c", "sleep 30"}
}

// TestPTYHighThroughputAndGrandchildKill verifies that aymanbagabas/go-pty
// combined with Windows JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE (POSIX PGID on
// Linux/macOS) streams high-throughput output without deadlock and kills both
// parent and spawned grandchild processes cleanly on Close.
func TestPTYHighThroughputAndGrandchildKill(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	var name string
	var args []string

	if runtime.GOOS == "windows" {
		// Use [Console]::WriteLine inside a plain loop rather than PowerShell's
		// Write-Output pipeline so >115KB streams directly into ConPTY at high
		// throughput without PowerShell formatter overhead under -race CI load.
		script := "$gc = Start-Process -FilePath powershell.exe -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60' -PassThru -WindowStyle Hidden; " +
			"Set-Content -Path '" + pidFile + "' -Value $gc.Id; " +
			"[Console]::WriteLine('GRANDCHILD_PID=' + $gc.Id); " +
			"for ($i = 1; $i -le 1500; $i++) { [Console]::WriteLine('BURST_LINE_' + $i + '_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX') }; " +
			"[Console]::WriteLine('BURST_DONE'); " +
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

	type readResult struct {
		bytesRead int
		burstDone bool
		gcPID     int
	}
	resCh := make(chan readResult, 1)
	startedCh := make(chan struct{}, 1)
	progressCh := make(chan struct{}, 1)
	go func() {
		var buf bytes.Buffer
		tmp := make([]byte, 8192)
		var gcPID int
		signaledStart := false
		for {
			n, rErr := sess.Read(tmp)
			if n > 0 {
				if !signaledStart {
					signaledStart = true
					select {
					case startedCh <- struct{}{}:
					default:
					}
				}
				select {
				case progressCh <- struct{}{}:
				default:
				}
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

	// Decouple shell/ConPTY cold-start from high-throughput streaming so heavy
	// Windows -race CI load does not trip a false timeout before the shell emits
	// its first byte, while a stalled ConPTY reader still fails quickly.
	startupTimeout := 15 * time.Second
	burstTimeout := 20 * time.Second
	stallTimeout := 15 * time.Second
	if runtime.GOOS == "windows" {
		startupTimeout = 45 * time.Second
		burstTimeout = 45 * time.Second
	}

	var res readResult
	gotResult := false
	startupTimer := time.NewTimer(startupTimeout)
	select {
	case res = <-resCh:
		gotResult = true
	case <-startedCh:
	case <-startupTimer.C:
		t.Fatalf("timed out after %v waiting for PTY shell startup output", startupTimeout)
	}
	startupTimer.Stop()

	if !gotResult {
		burstTimer := time.NewTimer(burstTimeout)
		defer burstTimer.Stop()
		stallTimer := time.NewTimer(stallTimeout)
		defer stallTimer.Stop()
		for !gotResult {
			select {
			case res = <-resCh:
				gotResult = true
			case <-progressCh:
				if !stallTimer.Stop() {
					select {
					case <-stallTimer.C:
					default:
					}
				}
				stallTimer.Reset(stallTimeout)
			case <-stallTimer.C:
				t.Fatalf("PTY stream stalled for %v before BURST_DONE (possible ConPTY deadlock)", stallTimeout)
			case <-burstTimer.C:
				t.Fatalf("timed out after %v waiting for high-throughput PTY burst (possible ConPTY deadlock)", burstTimeout)
			}
		}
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

	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close failed: %v", err)
	}
	_ = sess.Wait()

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

// TestPTYConcurrentResizeAndCloseZeroRace verifies Guard 4: concurrent Resize
// calls alongside Close never data-race under -race and reject invalid sizes.
func TestPTYConcurrentResizeAndCloseZeroRace(t *testing.T) {
	name, args := sleepShellCmd()
	sess, err := pty.Start(80, 24, name, args...)
	if err != nil {
		t.Fatalf("pty.Start: %v", err)
	}
	defer func() {
		_ = sess.Close()
	}()

	// Invalid dimensions must be rejected.
	invalidSizes := [][2]int{
		{0, 24},
		{80, 0},
		{-1, 24},
		{pty.MaxCols + 1, 24},
		{80, pty.MaxRows + 1},
	}
	for _, dim := range invalidSizes {
		if err := sess.Resize(dim[0], dim[1]); !errors.Is(err, pty.ErrInvalidDimensions) {
			t.Fatalf("Resize(%d, %d) error = %v, want ErrInvalidDimensions", dim[0], dim[1], err)
		}
	}

	// Hammer Resize concurrently while Close fires mid-flight.
	var wg sync.WaitGroup
	startCh := make(chan struct{})
	for i := range 6 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-startCh
			for step := range 25 {
				cols := 80 + (worker*5+step)%40
				rows := 24 + (worker+step)%20
				_ = sess.Resize(cols, rows)
			}
		}(i)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-startCh
		_ = sess.Close()
	}()

	close(startCh)
	wg.Wait()
	_ = sess.Wait()

	// Resize after Close must return ErrSessionClosed.
	if err := sess.Resize(100, 30); !errors.Is(err, pty.ErrSessionClosed) {
		t.Fatalf("Resize after Close error = %v, want ErrSessionClosed", err)
	}
}

// TestPTYStartRejectsInvalidDimensions verifies Start rejects negative or
// oversized terminal grid dimensions before spawning any OS process.
func TestPTYStartRejectsInvalidDimensions(t *testing.T) {
	if _, err := pty.Start(-10, 24, "echo", "hi"); !errors.Is(err, pty.ErrInvalidDimensions) {
		t.Fatalf("expected ErrInvalidDimensions for negative cols, got %v", err)
	}
	if _, err := pty.Start(80, pty.MaxRows+10, "echo", "hi"); !errors.Is(err, pty.ErrInvalidDimensions) {
		t.Fatalf("expected ErrInvalidDimensions for oversized rows, got %v", err)
	}
}

// TestByteRingBufferUTF8BoundaryAlignment verifies Guard 1: when scrollback
// wraps across a multi-byte UTF-8 rune, Snapshot(true) trims orphaned
// continuation bytes so replay starts cleanly on a valid UTF-8 rune.
func TestByteRingBufferUTF8BoundaryAlignment(t *testing.T) {
	rb := pty.NewByteRingBuffer(10)
	// "你好世界" is 4 runes * 3 bytes = 12 bytes -> wraps 2 bytes into first rune.
	rb.Append([]byte("你好世界"))
	if !rb.Truncated() {
		t.Fatal("expected ring buffer to report Truncated() == true")
	}
	snap := rb.Snapshot(true)
	if !utf8.Valid(snap) {
		t.Fatalf("expected valid UTF-8 after alignment, got %x", snap)
	}
	if string(snap) != "好世界" {
		t.Fatalf("aligned snapshot = %q, want %q", string(snap), "好世界")
	}
}

// TestPTYManagerLifecycleAndSubscription verifies Manager quotas, UTF-8
// incremental writes, scrollback replay, and clean exit-code capture.
func TestPTYManagerLifecycleAndSubscription(t *testing.T) {
	ctx := context.Background()
	mgr := pty.NewManager(pty.ManagerConfig{
		MaxPerWorktree: 1,
		MaxTotal:       2,
	})
	defer func() {
		_ = mgr.CloseAll()
	}()

	var cmd string
	var args []string
	if runtime.GOOS == "windows" {
		cmd = "powershell.exe"
		args = []string{"-NoProfile", "-Command", "Write-Output 'HELLO_PTY_MANAGER'; exit 0"}
	} else {
		cmd = "sh"
		args = []string{"-c", "echo HELLO_PTY_MANAGER; exit 0"}
	}

	ms, err := mgr.Create(ctx, pty.CreateRequest{
		ID:         "term-1",
		WorktreeID: "wt-1",
		Cols:       100,
		Rows:       30,
		Command:    cmd,
		Args:       args,
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Second terminal in same worktree must hit per-worktree quota.
	if _, err := mgr.Create(ctx, pty.CreateRequest{
		ID:         "term-2",
		WorktreeID: "wt-1",
		Cols:       80,
		Rows:       24,
		Command:    cmd,
		Args:       args,
	}); !errors.Is(err, pty.ErrSessionLimitReached) {
		t.Fatalf("expected ErrSessionLimitReached, got %v", err)
	}

	sub := ms.Subscribe()
	defer sub.Cancel()

	var collected bytes.Buffer
	collected.Write(sub.Replay)
	gotExit := false
	exitCode := -1

	timeout := time.After(15 * time.Second)
	for !gotExit {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				gotExit = true
				break
			}
			if len(ev.Output) > 0 {
				collected.Write(ev.Output)
			}
			if ev.Exited {
				gotExit = true
				exitCode = ev.ExitCode
			}
		case <-timeout:
			t.Fatalf("timed out waiting for managed PTY exit; output=%q", collected.String())
		}
	}

	if !strings.Contains(collected.String(), "HELLO_PTY_MANAGER") {
		t.Fatalf("expected HELLO_PTY_MANAGER in output, got %q", collected.String())
	}
	if exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d", exitCode)
	}
	if err := mgr.Delete("term-1"); err != nil {
		t.Fatalf("mgr.Delete: %v", err)
	}
}

func TestPTYDefaultEnvSanitizesHostSecrets(t *testing.T) {
	t.Setenv("ELLO_API_TOKEN", "pty-secret-api-token-123")
	t.Setenv("OPENAI_API_KEY", "sk-pty-secret-openai-456")

	var cmd string
	var args []string
	if runtime.GOOS == "windows" {
		cmd = "powershell.exe"
		args = []string{"-NoProfile", "-Command", "Write-Output ('TOK=' + $env:ELLO_API_TOKEN + ';OAI=' + $env:OPENAI_API_KEY); exit 0"}
	} else {
		cmd = "sh"
		args = []string{"-c", "echo TOK=$ELLO_API_TOKEN; echo OAI=$OPENAI_API_KEY; exit 0"}
	}

	sess, err := pty.Start(80, 24, cmd, args...)
	if err != nil {
		t.Fatalf("pty.Start: %v", err)
	}
	defer func() { _ = sess.Close() }()

	var out bytes.Buffer
	tmp := make([]byte, 4096)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			n, rErr := sess.Read(tmp)
			if n > 0 {
				out.Write(tmp[:n])
			}
			if rErr != nil {
				return
			}
		}
	}()
	_ = sess.Wait()
	_ = sess.Close()
	<-done

	text := out.String()
	if strings.Contains(text, "pty-secret-api-token-123") || strings.Contains(text, "sk-pty-secret-openai-456") {
		t.Fatalf("PTY leaked host secrets into default subprocess env: %q", text)
	}
}
