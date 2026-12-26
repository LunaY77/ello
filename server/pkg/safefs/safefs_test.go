package safefs_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

func TestSyntaxGuardsRejectWindowsSmugglingAndReservedNames(t *testing.T) {
	t.Parallel()

	badRaw := []string{
		"",
		"   ",
		"abc\x00def",
		`\\?\C:\secret.txt`,
		`\\.\pipe\docker_engine`,
		`\??\C:\secret.txt`,
		`/??/C:/secret.txt`,
		`\??/C:/secret.txt`,
		`/??\C:\secret.txt`,
		`\/?\C:\secret.txt`,
		`/\?/C:/secret.txt`,
		`\/.\pipe\docker_engine`,
		`\\server\share\file`,
		`//server/share/file`,
		`C:relative.txt`,
		`C:`,
		`notes.txt:stream`,
		`key.pem::$DATA`,
	}
	for _, raw := range badRaw {
		if err := safefs.RejectForbiddenRawSyntax(raw); !errors.Is(err, safefs.ErrUnsafePath) {
			t.Errorf("RejectForbiddenRawSyntax(%q) = %v, want ErrUnsafePath", raw, err)
		}
	}

	if got := safefs.StripExtendedPrefix(`\??\UNC\host\share`); got != `\\host\share` {
		t.Fatalf("StripExtendedPrefix NT UNC = %q, want \\\\host\\share", got)
	}
	if got := safefs.StripExtendedPrefix(`\??/UNC/host/share`); got != `\\host/share` {
		t.Fatalf("StripExtendedPrefix mixed-slash NT UNC = %q, want \\\\host/share", got)
	}
	if got := safefs.StripExtendedPrefix(`/??\C:\foo`); got != `C:\foo` {
		t.Fatalf("StripExtendedPrefix mixed-slash NT = %q, want C:\\foo", got)
	}
	if got := safefs.StripExtendedPrefix(`\\?\C:\foo`); got != `C:\foo` {
		t.Fatalf("StripExtendedPrefix extended = %q, want C:\\foo", got)
	}

	badSegs := []string{"..", "a/../b", "file.", "file ", "CON", "con.txt", "CON .txt", "NUL   .log", "com1", "lpt9.dat"}
	for _, seg := range badSegs {
		if !safefs.HasUnsafeSegment(seg) {
			t.Errorf("HasUnsafeSegment(%q) = false, want true", seg)
		}
	}

	goodSegs := []string{"src/main.go", "console.go", "null_check.go", ".env", "a.b.c"}
	for _, seg := range goodSegs {
		if safefs.HasUnsafeSegment(seg) {
			t.Errorf("HasUnsafeSegment(%q) = true, want false", seg)
		}
	}
}

func TestSandboxConfinementAndSymlinkRejection(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()

	sb, err := safefs.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sb.Close() }()

	if _, err := sb.WriteFile("sub/hello.txt", []byte("world"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	data, _, err := sb.ReadFile("sub/hello.txt")
	if err != nil || string(data) != "world" {
		t.Fatalf("ReadFile = (%q, %v), want world", string(data), err)
	}
	if _, _, err := sb.Resolve("../escape.txt", false); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("expected ErrUnsafePath on traversal, got %v", err)
	}

	if runtime.GOOS != "windows" {
		if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("top"), 0o600); err != nil {
			t.Fatalf("write outside: %v", err)
		}
		linkPath := filepath.Join(root, "escape_link")
		if err := os.Symlink(outside, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if _, _, err := sb.Resolve("escape_link/secret.txt", false); !errors.Is(err, safefs.ErrUnsafePath) {
			t.Fatalf("expected ErrUnsafePath through symlink, got %v", err)
		}
		dangling := filepath.Join(root, "dangling_link")
		if err := os.Symlink(filepath.Join(outside, "missing"), dangling); err != nil {
			t.Fatalf("dangling symlink: %v", err)
		}
		if _, _, err := sb.Resolve("dangling_link/child.txt", false); !errors.Is(err, safefs.ErrUnsafePath) {
			t.Fatalf("expected ErrUnsafePath through dangling symlink, got %v", err)
		}
	}
}

func TestWriteSecretFileExclusiveAndReplaceAtomic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dst := filepath.Join(dir, "nested", "secret.json")

	published, err := safefs.WriteSecretFileExclusive(dst, []byte(`{"v":1}`))
	if err != nil || !published {
		t.Fatalf("WriteSecretFileExclusive first = (%v, %v), want (true, nil)", published, err)
	}
	published2, err := safefs.WriteSecretFileExclusive(dst, []byte(`{"v":2}`))
	if err != nil || published2 {
		t.Fatalf("WriteSecretFileExclusive second = (%v, %v), want (false, nil)", published2, err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil || string(raw) != `{"v":1}` {
		t.Fatalf("secret file content = (%q, %v), want v1", string(raw), err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(dst)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("secret file perm = %o, want 0600", fi.Mode().Perm())
		}
	}

	if err := safefs.ReplaceFileAtomic(dst, []byte(`{"v":3}`), 0o600, true); err != nil {
		t.Fatalf("ReplaceFileAtomic: %v", err)
	}
	raw3, err := os.ReadFile(dst)
	if err != nil || string(raw3) != `{"v":3}` {
		t.Fatalf("replaced content = (%q, %v), want v3", string(raw3), err)
	}
}

func TestValidateSecretFilePathRejectsTrailingSpaceAndAncestorReservedNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	badPaths := []string{
		filepath.Join(dir, "secret.json "),
		filepath.Join(dir, "secret.json."),
		filepath.Join(dir, "CON", "secret.json"),
		filepath.Join(dir, "NUL .dir", "secret.json"),
		filepath.Join(dir, "sub ", "secret.json"),
		`\??/C:/ello/secret.json`,
		`/??\C:\ello\secret.json`,
	}
	for _, p := range badPaths {
		if err := safefs.ValidateSecretFilePath(p); !errors.Is(err, safefs.ErrUnsafePath) {
			t.Errorf("ValidateSecretFilePath(%q) = %v, want ErrUnsafePath", p, err)
		}
	}
	if err := safefs.ValidateSecretFilePath(filepath.Join(dir, "nested", "server_identity.json")); err != nil {
		t.Fatalf("ValidateSecretFilePath(valid) unexpected error: %v", err)
	}
	for _, mixedUNC := range []string{`/\evil.example/share`, `\/evil.example\share`} {
		if err := safefs.RejectForbiddenRawSyntax(mixedUNC); !errors.Is(err, safefs.ErrUnsafePath) {
			t.Errorf("RejectForbiddenRawSyntax(%q) = %v, want ErrUnsafePath", mixedUNC, err)
		}
	}
}

func TestScratchDirForDeterministicHashedLayout(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "ello-home")
	const sessionID = "sess_01JABCXYZ"

	got := safefs.ScratchDirFor(home, sessionID)
	sum := sha256.Sum256([]byte(sessionID))
	want := filepath.Join(home, "chat-scratch", hex.EncodeToString(sum[:])[:32])
	if got != want {
		t.Fatalf("ScratchDirFor(%q, %q) = %q, want %q", home, sessionID, got, want)
	}

	// Whitespace around inputs is trimmed before hashing/joining.
	if trimmed := safefs.ScratchDirFor("  "+home+"  ", "  "+sessionID+"  "); trimmed != want {
		t.Fatalf("ScratchDirFor with surrounding spaces = %q, want %q", trimmed, want)
	}

	// Distinct session IDs map to distinct hashed directories.
	other := safefs.ScratchDirFor(home, "sess_other")
	if other == "" || other == got {
		t.Fatalf("expected distinct scratch dir for other session, got %q", other)
	}

	// Traversal-like session IDs still hash to a flat 32-hex leaf inside chat-scratch.
	weird := safefs.ScratchDirFor(home, "../../CON:ads")
	if filepath.Dir(weird) != filepath.Join(home, "chat-scratch") || len(filepath.Base(weird)) != 32 {
		t.Fatalf("unexpected scratch dir for traversal session ID: %q", weird)
	}

	// Blank home or session ID returns empty string.
	if got := safefs.ScratchDirFor("", sessionID); got != "" {
		t.Fatalf("ScratchDirFor empty home = %q, want empty", got)
	}
	if got := safefs.ScratchDirFor(home, "   "); got != "" {
		t.Fatalf("ScratchDirFor blank session = %q, want empty", got)
	}
}

func TestOpenReadSharedAndConcurrentReplaceFileAtomic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "models.json")

	// Missing file returns os.ErrNotExist.
	if _, err := safefs.OpenReadShared(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenReadShared(missing) err = %v, want os.ErrNotExist", err)
	}

	if err := safefs.ReplaceFileAtomic(target, []byte(`{"version":0}`), 0o600, false); err != nil {
		t.Fatalf("initial ReplaceFileAtomic: %v", err)
	}

	// Verify single OpenReadShared read returns valid contents.
	f, err := safefs.OpenReadShared(target)
	if err != nil {
		t.Fatalf("OpenReadShared: %v", err)
	}
	initialRaw, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(initialRaw) != `{"version":0}` {
		t.Fatalf("OpenReadShared read = (%q, %v), want version 0", string(initialRaw), err)
	}

	// Verify ReplaceFileAtomic succeeds while an OpenReadShared reader holds the
	// previous version open, preserving old contents on the open handle while
	// fresh opens observe the replaced contents (POSIX rename semantics).
	held, err := safefs.OpenReadShared(target)
	if err != nil {
		t.Fatalf("OpenReadShared before replace: %v", err)
	}
	defer func() { _ = held.Close() }()

	if err := safefs.ReplaceFileAtomic(target, []byte(`{"version":1}`), 0o600, false); err != nil {
		t.Fatalf("ReplaceFileAtomic while OpenReadShared handle held: %v", err)
	}

	heldRaw, err := io.ReadAll(held)
	if err != nil || string(heldRaw) != `{"version":0}` {
		t.Fatalf("held OpenReadShared read = (%q, %v), want version 0", string(heldRaw), err)
	}
	_ = held.Close()

	afterF, err := safefs.OpenReadShared(target)
	if err != nil {
		t.Fatalf("OpenReadShared after replace: %v", err)
	}
	afterRaw, err := io.ReadAll(afterF)
	_ = afterF.Close()
	if err != nil || string(afterRaw) != `{"version":1}` {
		t.Fatalf("post-replace OpenReadShared read = (%q, %v), want version 1", string(afterRaw), err)
	}

	// Hammer the same path concurrently with OpenReadShared readers and
	// ReplaceFileAtomic writers to verify zero sharing/access-denied errors
	// and atomic whole-document reads on all platforms.
	const (
		writerIters = 25
		readerCount = 4
	)
	stopReaders := make(chan struct{})
	errCh := make(chan error, readerCount+1)
	var wg sync.WaitGroup

	for range readerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				rf, openErr := safefs.OpenReadShared(target)
				if openErr != nil {
					errCh <- fmt.Errorf("concurrent OpenReadShared: %w", openErr)
					return
				}
				raw, readErr := io.ReadAll(rf)
				_ = rf.Close()
				if readErr != nil {
					errCh <- fmt.Errorf("concurrent read: %w", readErr)
					return
				}
				var payload struct {
					Version int `json:"version"`
				}
				if uErr := json.Unmarshal(raw, &payload); uErr != nil {
					errCh <- fmt.Errorf("torn read %q: %w", string(raw), uErr)
					return
				}
			}
		}()
	}

	for i := 1; i <= writerIters; i++ {
		body := fmt.Sprintf(`{"version":%d}`, i)
		if wErr := safefs.ReplaceFileAtomic(target, []byte(body), 0o600, false); wErr != nil {
			errCh <- fmt.Errorf("ReplaceFileAtomic iter %d: %w", i, wErr)
			break
		}
	}
	close(stopReaders)
	wg.Wait()
	close(errCh)

	for rErr := range errCh {
		t.Fatalf("concurrent read/replace failed: %v", rErr)
	}
}

func TestSandboxReadFileRejectsDirectoryAndOversizedFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	sb, err := safefs.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sb.Close() }()

	if _, err := sb.WriteFile("dir/file.txt", []byte("12345"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, _, err := sb.ReadFile("dir"); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("ReadFile(dir) = %v, want ErrUnsafePath", err)
	}

	// Exact limit passes; 1 byte over limit fails with ErrFileTooLarge.
	data, _, err := sb.ReadFileLimit("dir/file.txt", 5)
	if err != nil || string(data) != "12345" {
		t.Fatalf("ReadFileLimit(exact=5) = (%q, %v), want 12345", string(data), err)
	}
	if _, _, err := sb.ReadFileLimit("dir/file.txt", 4); !errors.Is(err, safefs.ErrFileTooLarge) {
		t.Fatalf("ReadFileLimit(limit=4) = %v, want ErrFileTooLarge", err)
	}

	// Oversized file above DefaultMaxReadFileBytes is rejected via sparse Truncate
	// without allocating 32 MiB on disk or in memory.
	bigPath := filepath.Join(root, "oversized.bin")
	bf, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create oversized sparse file: %v", err)
	}
	if err := bf.Truncate(safefs.DefaultMaxReadFileBytes + 1); err != nil {
		_ = bf.Close()
		t.Fatalf("truncate sparse file: %v", err)
	}
	_ = bf.Close()

	if _, _, err := sb.ReadFile("oversized.bin"); !errors.Is(err, safefs.ErrFileTooLarge) {
		t.Fatalf("ReadFile(oversized.bin) = %v, want ErrFileTooLarge", err)
	}
}
