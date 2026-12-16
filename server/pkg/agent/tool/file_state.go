package tool

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// FileFingerprint records the modification timestamp and optional content digest
// of a file at the moment it was last read or written by the Agent.
type FileFingerprint struct {
	ModTime time.Time
	SHA256  string
}

// FileState tracks previously read files (mtime + sha256) to prevent blind
// overwrites and detect concurrent external edits before write/edit operations.
type FileState struct {
	mu   sync.RWMutex
	seen map[string]FileFingerprint
}

// NewFileState creates an empty concurrency-safe FileState tracker.
func NewFileState() *FileState {
	return &FileState{
		seen: make(map[string]FileFingerprint, 32),
	}
}

// Record stores the observed mtime and optional raw content hash for canonicalPath.
func (s *FileState) Record(canonicalPath string, modTime time.Time, content []byte) {
	if s == nil || canonicalPath == "" {
		return
	}
	key := normalizeStateKey(canonicalPath)
	fp := FileFingerprint{
		ModTime: modTime.UTC(),
	}
	if content != nil {
		sum := sha256.Sum256(content)
		fp.SHA256 = hex.EncodeToString(sum[:])
	}
	s.mu.Lock()
	s.seen[key] = fp
	s.mu.Unlock()
}

// Check verifies that canonicalPath was previously read and has neither changed
// modification time nor content digest since that read.
func (s *FileState) Check(canonicalPath, display string, modTime time.Time, content []byte) error {
	if s == nil {
		return nil
	}
	key := normalizeStateKey(canonicalPath)
	s.mu.RLock()
	fp, ok := s.seen[key]
	s.mu.RUnlock()
	if !ok {
		return agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s exists but has not been read. Read it first before overwriting.", display))
	}
	if !fp.ModTime.Equal(modTime.UTC()) {
		return agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s has been modified since it was last read. Read it again before overwriting.", display))
	}
	if fp.SHA256 != "" && content != nil {
		sum := sha256.Sum256(content)
		if fp.SHA256 != hex.EncodeToString(sum[:]) {
			return agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s content hash changed since it was last read. Read it again before overwriting.", display))
		}
	}
	return nil
}

// Forget removes any recorded fingerprint for canonicalPath.
func (s *FileState) Forget(canonicalPath string) {
	if s == nil || canonicalPath == "" {
		return
	}
	key := normalizeStateKey(canonicalPath)
	s.mu.Lock()
	delete(s.seen, key)
	s.mu.Unlock()
}

// Has reports whether canonicalPath has a recorded read fingerprint.
func (s *FileState) Has(canonicalPath string) bool {
	if s == nil || canonicalPath == "" {
		return false
	}
	key := normalizeStateKey(canonicalPath)
	s.mu.RLock()
	_, ok := s.seen[key]
	s.mu.RUnlock()
	return ok
}

func normalizeStateKey(p string) string {
	cleaned := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}
