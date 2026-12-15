package journal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

// Options configures a DAG JSONL v4 journal Store.
type Options struct {
	BaseDir        string
	SyncOnWrite    *bool
	MaxRecordBytes int64
}

// Store manages append-only `<session_id>.v4.jsonl` journal files under a root
// directory, serializing writes per session while allowing concurrent lock-free
// O(k) random-offset reads via (*os.File).ReadAt on all platforms.
type Store struct {
	baseDir        string
	syncOnWrite    bool
	maxRecordBytes int64

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewStore creates a Store rooted at opts.BaseDir (creating the directory if needed).
func NewStore(opts Options) (*Store, error) {
	if strings.TrimSpace(opts.BaseDir) == "" {
		return nil, errors.New("journal base directory is required")
	}
	absDir, err := filepath.Abs(opts.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve journal base directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, fmt.Errorf("create journal base directory: %w", err)
	}
	syncWrite := true
	if opts.SyncOnWrite != nil {
		syncWrite = *opts.SyncOnWrite
	}
	maxBytes := opts.MaxRecordBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRecordBytes
	}
	return &Store{
		baseDir:        absDir,
		syncOnWrite:    syncWrite,
		maxRecordBytes: maxBytes,
		locks:          make(map[string]*sync.Mutex),
	}, nil
}

// SessionPath returns the safe absolute `.v4.jsonl` file path for sessionID.
func (s *Store) SessionPath(sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	return filepath.Join(s.baseDir, sessionID+".v4.jsonl"), nil
}

// Append writes rec as a normalized LF-terminated JSONL v4 line to sessionID's
// journal file, optionally fsyncs, and returns its exact (ByteOffset, ByteLength).
func (s *Store) Append(ctx context.Context, sessionID string, rec Record) (Location, error) {
	locs, err := s.AppendBatch(ctx, sessionID, []Record{rec})
	if err != nil {
		return Location{}, err
	}
	return locs[0], nil
}

// AppendBatch writes multiple records sequentially to sessionID's journal file
// under a single per-session mutex acquisition and single fsync, returning each
// record's exact byte offset and length.
func (s *Store) AppendBatch(ctx context.Context, sessionID string, records []Record) ([]Location, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}
	path, err := s.SessionPath(sessionID)
	if err != nil {
		return nil, err
	}

	encoded := make([][]byte, 0, len(records))
	for _, rec := range records {
		line, encErr := EncodeLine(rec)
		if encErr != nil {
			return nil, encErr
		}
		if int64(len(line)) > s.maxRecordBytes {
			return nil, fmt.Errorf("%w: record length %d exceeds max %d", ErrInvalidBounds, len(line), s.maxRecordBytes)
		}
		encoded = append(encoded, line)
	}

	lock := s.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return appendLinesLocked(path, records, encoded, s.syncOnWrite)
}

// ReadAt reads and decodes a single JSONL v4 record at loc using (*os.File).ReadAt.
func (s *Store) ReadAt(ctx context.Context, sessionID string, loc Location) (*Record, error) {
	recs, err := s.ReadBatch(ctx, sessionID, []Location{loc})
	if err != nil {
		return nil, err
	}
	return recs[0], nil
}

// ReadBatch performs O(k) random-offset reads via (*os.File).ReadAt in the
// exact order requested by locs (including out-of-order or duplicate offsets).
func (s *Store) ReadBatch(ctx context.Context, sessionID string, locs []Location) ([]*Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(locs) == 0 {
		return []*Record{}, nil
	}
	path, err := s.SessionPath(sessionID)
	if err != nil {
		return nil, err
	}
	return ReadAtLocations(ctx, path, locs, s.maxRecordBytes)
}

// ReadNodes reads and decodes the JSONL v4 records indexed by SQLite
// session_nodes rows in the exact order given.
func (s *Store) ReadNodes(ctx context.Context, sessionID string, nodes []*model.SessionNode) ([]*Record, error) {
	if len(nodes) == 0 {
		return []*Record{}, nil
	}
	locs := make([]Location, 0, len(nodes))
	for _, node := range nodes {
		locs = append(locs, LocationFromNode(node))
	}
	return s.ReadBatch(ctx, sessionID, locs)
}

// ReadAtLocations opens path read-only and reads each requested byte slice via
// (*os.File).ReadAt (pread on POSIX, overlapped ReadFile on Windows), strictly
// enforcing bounds, EOF, and v4 JSON validity.
func ReadAtLocations(
	ctx context.Context,
	path string,
	locs []Location,
	maxRecordBytes int64,
) ([]*Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(locs) == 0 {
		return []*Record{}, nil
	}
	if maxRecordBytes <= 0 {
		maxRecordBytes = DefaultMaxRecordBytes
	}
	for _, loc := range locs {
		if err := validateLocationBounds(loc, maxRecordBytes); err != nil {
			return nil, err
		}
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open journal file %q: %w", filepath.Base(path), err)
	}
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat journal file %q: %w", filepath.Base(path), err)
	}
	fileSize := info.Size()

	records := make([]*Record, 0, len(locs))
	for _, loc := range locs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rec, readErr := readSingleLocation(f, fileSize, loc)
		if readErr != nil {
			return nil, readErr
		}
		records = append(records, rec)
	}
	return records, nil
}

func readSingleLocation(f *os.File, fileSize int64, loc Location) (*Record, error) {
	if loc.ByteOffset > fileSize || loc.ByteOffset+loc.ByteLength > fileSize {
		return nil, fmt.Errorf(
			"%w: offset=%d length=%d exceeds file size %d for node %q",
			ErrShortRead, loc.ByteOffset, loc.ByteLength, fileSize, loc.NodeID,
		)
	}
	buf := make([]byte, loc.ByteLength)
	n, readErr := f.ReadAt(buf, loc.ByteOffset)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, fmt.Errorf("read journal at offset %d: %w", loc.ByteOffset, readErr)
	}
	if int64(n) != loc.ByteLength {
		return nil, fmt.Errorf(
			"%w: offset=%d expected=%d got=%d for node %q",
			ErrShortRead, loc.ByteOffset, loc.ByteLength, n, loc.NodeID,
		)
	}
	rec, decErr := DecodeLine(buf)
	if decErr != nil {
		return nil, fmt.Errorf("decode node %q at offset %d: %w", loc.NodeID, loc.ByteOffset, decErr)
	}
	return rec, nil
}

func appendLinesLocked(path string, records []Record, encoded [][]byte, syncOnWrite bool) ([]Location, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open journal file for append: %w", err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat journal file before append: %w", err)
	}
	offset := info.Size()
	locs := make([]Location, 0, len(encoded))

	for i, line := range encoded {
		written, writeErr := f.Write(line)
		if writeErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("write journal line for node %q: %w", records[i].NodeID, writeErr)
		}
		if written != len(line) {
			_ = f.Close()
			return nil, fmt.Errorf("short write for node %q: wrote %d of %d", records[i].NodeID, written, len(line))
		}
		locs = append(locs, Location{
			NodeID:     records[i].NodeID,
			ByteOffset: offset,
			ByteLength: int64(written),
		})
		offset += int64(written)
	}

	if syncOnWrite {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("fsync journal file: %w", err)
		}
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close journal file: %w", err)
	}
	return locs, nil
}

func (s *Store) lockFor(sessionID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock, ok := s.locks[sessionID]
	if !ok {
		lock = &sync.Mutex{}
		s.locks[sessionID] = lock
	}
	return lock
}

func validateLocationBounds(loc Location, maxRecordBytes int64) error {
	if loc.ByteOffset < 0 || loc.ByteLength <= 0 {
		return fmt.Errorf(
			"%w: offset=%d length=%d for node %q",
			ErrInvalidBounds, loc.ByteOffset, loc.ByteLength, loc.NodeID,
		)
	}
	if loc.ByteLength > maxRecordBytes {
		return fmt.Errorf(
			"%w: length=%d exceeds max=%d for node %q",
			ErrInvalidBounds, loc.ByteLength, maxRecordBytes, loc.NodeID,
		)
	}
	if loc.ByteOffset > math.MaxInt64-loc.ByteLength {
		return fmt.Errorf(
			"%w: offset+length overflow (offset=%d length=%d) for node %q",
			ErrInvalidBounds, loc.ByteOffset, loc.ByteLength, loc.NodeID,
		)
	}
	return nil
}

func validateSessionID(sessionID string) error {
	if sessionID == "" || len(sessionID) > 128 {
		return fmt.Errorf("%w: empty or too long", ErrInvalidSessionID)
	}
	if strings.ContainsAny(sessionID, `/\:`+"\x00") || strings.Contains(sessionID, "..") {
		return fmt.Errorf("%w: illegal path characters in %q", ErrInvalidSessionID, sessionID)
	}
	if strings.HasSuffix(sessionID, ".") || strings.HasSuffix(sessionID, " ") {
		return fmt.Errorf("%w: trailing dot or space in %q", ErrInvalidSessionID, sessionID)
	}
	for i := 0; i < len(sessionID); i++ {
		ch := sessionID[i]
		valid := (ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '_' || ch == '-'
		if !valid {
			return fmt.Errorf("%w: unsupported character %q in %q", ErrInvalidSessionID, ch, sessionID)
		}
	}
	if isWindowsReservedDeviceName(sessionID) {
		return fmt.Errorf("%w: reserved device name %q", ErrInvalidSessionID, sessionID)
	}
	return nil
}

func isWindowsReservedDeviceName(name string) bool {
	upper := strings.ToUpper(name)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		return upper[3] >= '1' && upper[3] <= '9'
	}
	return false
}
