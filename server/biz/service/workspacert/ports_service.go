package workspacert

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	maxPortCacheEntries = 256
	defaultPIDBatchSize = 200
)

var (
	lsofHexEscapeRe = regexp.MustCompile(`\\x([0-9a-fA-F]{2})`)
	listenSuffixRe  = regexp.MustCompile(`(?i)\s*\(LISTEN\)\s*$`)
)

// WorktreePIDProvider returns running root PIDs belonging to a worktree.
type WorktreePIDProvider interface {
	GetWorktreeRootPIDs(worktreeID string) []RootPIDEntry
}

// RawListeningSocket represents one parsed TCP LISTEN socket record.
type RawListeningSocket struct {
	PID         int
	ProcessName string
	Host        string
	Port        int
}

// CommandOutput captures external scanner command stdout/stderr/exit code.
type CommandOutput struct {
	ReturnCode int
	Stdout     string
	Stderr     string
}

// PortCommandRunner executes an external port-scanning command (e.g. lsof).
type PortCommandRunner func(ctx context.Context, argv []string, timeout time.Duration) (CommandOutput, error)

// PIDTreeResolver expands root PIDs into a pid -> optional terminalID map.
type PIDTreeResolver func(ctx context.Context, roots []RootPIDEntry) map[int]*string

// SocketScanner scans listening TCP sockets for pidToTerminal.
type SocketScanner func(ctx context.Context, pidToTerminal map[int]*string) []RawListeningSocket

// PortScanConfig configures PortScanner caching, timeouts, and test hooks.
type PortScanConfig struct {
	DB              *dal.DBPair
	PIDProviders    []WorktreePIDProvider
	CacheTTL        time.Duration
	CommandTimeout  time.Duration
	LsofBinary      string
	PIDBatchSize    int
	Clock           func() time.Time
	PIDTreeResolver PIDTreeResolver
	SocketScanner   SocketScanner
	CommandRunner   PortCommandRunner
}

type portCacheEntry struct {
	expiresAt time.Time
	items     []ListeningPort
}

// PortScanner discovers active TCP listening ports across a worktree's PTY
// process trees with 5s TTL caching and per-worktree single-flight locking (HTTP-186).
type PortScanner struct {
	db              *dal.DBPair
	cacheTTL        time.Duration
	commandTimeout  time.Duration
	lsofBinary      string
	pidBatchSize    int
	clock           func() time.Time
	pidTreeResolver PIDTreeResolver
	socketScanner   SocketScanner
	commandRunner   PortCommandRunner

	mu        sync.Mutex
	providers []WorktreePIDProvider
	cache     map[string]portCacheEntry
	wtLocks   map[string]*sync.Mutex
}

// NewPortScanner constructs a PortScanner with platform-appropriate socket discovery.
func NewPortScanner(cfg PortScanConfig) *PortScanner {
	ttl := cfg.CacheTTL
	if ttl == 0 {
		ttl = DefaultPortCacheTTL
	}
	timeout := cfg.CommandTimeout
	if timeout <= 0 {
		timeout = DefaultPortScanTimeout
	}
	lsofBin := strings.TrimSpace(cfg.LsofBinary)
	if lsofBin == "" {
		lsofBin = "lsof"
	}
	batchSize := cfg.PIDBatchSize
	if batchSize <= 0 {
		batchSize = defaultPIDBatchSize
	}
	clk := cfg.Clock
	if clk == nil {
		clk = time.Now
	}
	resolver := cfg.PIDTreeResolver
	if resolver == nil {
		resolver = collectDescendantPIDTree
	}
	providers := append([]WorktreePIDProvider(nil), cfg.PIDProviders...)
	s := &PortScanner{
		db:              cfg.DB,
		cacheTTL:        ttl,
		commandTimeout:  timeout,
		lsofBinary:      lsofBin,
		pidBatchSize:    batchSize,
		clock:           clk,
		pidTreeResolver: resolver,
		socketScanner:   cfg.SocketScanner,
		commandRunner:   cfg.CommandRunner,
		providers:       providers,
		cache:           make(map[string]portCacheEntry),
		wtLocks:         make(map[string]*sync.Mutex),
	}
	return s
}

// AddPIDProvider registers an additional root-PID provider for port scanning.
func (s *PortScanner) AddPIDProvider(provider WorktreePIDProvider) {
	if provider == nil {
		return
	}
	s.mu.Lock()
	s.providers = append(s.providers, provider)
	s.mu.Unlock()
}

// Invalidate evicts cached port scan results for worktreeID (or all worktrees when empty).
func (s *PortScanner) Invalidate(worktreeID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if worktreeID == "" {
		clear(s.cache)
		return
	}
	delete(s.cache, worktreeID)
}

// ListWorktreePorts returns listening TCP ports owned by worktreeID (HTTP-186).
func (s *PortScanner) ListWorktreePorts(
	ctx context.Context,
	worktreeID string,
	forceRefresh bool,
) (*ListeningPortListResponse, error) {
	items, err := s.ScanWorktree(ctx, worktreeID, forceRefresh)
	if err != nil {
		return nil, err
	}
	return &ListeningPortListResponse{
		WorktreeID: worktreeID,
		Items:      items,
		HasMore:    false,
	}, nil
}

// ScanWorktree discovers listening TCP ports for worktreeID with 5s TTL caching.
func (s *PortScanner) ScanWorktree(ctx context.Context, worktreeID string, forceRefresh bool) ([]ListeningPort, error) {
	if s.db != nil {
		w := s.db.ReaderQuery.Worktree
		if _, err := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage("Worktree not found.").
					WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
			}
			return nil, fmt.Errorf("load worktree %q: %w", worktreeID, err)
		}
	}
	if !forceRefresh {
		if cached, ok := s.readFreshCache(worktreeID); ok {
			return cached, nil
		}
	}

	wtMu := s.worktreeLock(worktreeID)
	wtMu.Lock()
	defer wtMu.Unlock()

	if !forceRefresh {
		if cached, ok := s.readFreshCache(worktreeID); ok {
			return cached, nil
		}
	}

	roots := s.collectRootPIDs(worktreeID)
	pidToTerm := s.pidTreeResolver(ctx, roots)
	var items []ListeningPort
	if len(pidToTerm) == 0 {
		items = []ListeningPort{}
	} else {
		raw := s.scanListeningSockets(ctx, pidToTerm)
		items = buildListeningPorts(worktreeID, raw, pidToTerm)
	}
	s.storeCache(worktreeID, items)
	return append([]ListeningPort(nil), items...), nil
}

func (s *PortScanner) scanListeningSockets(ctx context.Context, pidToTerm map[int]*string) []RawListeningSocket {
	if s.socketScanner != nil {
		return s.socketScanner(ctx, pidToTerm)
	}
	if s.commandRunner != nil {
		if sockets, ok := s.scanWithCommandRunner(ctx, pidToTerm); ok {
			return sockets
		}
	}
	return scanPlatformListeningSockets(ctx, s.lsofBinary, s.pidBatchSize, s.commandTimeout, pidToTerm)
}

func (s *PortScanner) scanWithCommandRunner(ctx context.Context, pidToTerm map[int]*string) ([]RawListeningSocket, bool) {
	pids := sortedPIDKeys(pidToTerm)
	var out []RawListeningSocket
	for _, batch := range chunkInts(pids, s.pidBatchSize) {
		argv := []string{s.lsofBinary, "-nP", "-iTCP", "-sTCP:LISTEN", "-a", "-p", joinIntCSV(batch), "-F", "pcn"}
		res, err := s.commandRunner(ctx, argv, s.commandTimeout)
		if err != nil {
			return nil, false
		}
		if res.ReturnCode == 0 || (res.ReturnCode == 1 && strings.TrimSpace(res.Stdout) != "") {
			out = append(out, ParseLsofOutput(res.Stdout)...)
			continue
		}
		if res.ReturnCode == 1 {
			continue
		}
		return nil, false
	}
	return out, true
}

func (s *PortScanner) worktreeLock(worktreeID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.wtLocks[worktreeID]
	if !ok {
		m = &sync.Mutex{}
		s.wtLocks[worktreeID] = m
	}
	return m
}

func (s *PortScanner) readFreshCache(worktreeID string) ([]ListeningPort, bool) {
	if s.cacheTTL <= 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[worktreeID]
	if ok && entry.expiresAt.After(s.clock()) {
		return append([]ListeningPort(nil), entry.items...), true
	}
	return nil, false
}

func (s *PortScanner) storeCache(worktreeID string, items []ListeningPort) {
	if s.cacheTTL <= 0 {
		return
	}
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) >= maxPortCacheEntries {
		for k, v := range s.cache {
			if !v.expiresAt.After(now) {
				delete(s.cache, k)
			}
		}
	}
	s.cache[worktreeID] = portCacheEntry{
		expiresAt: now.Add(s.cacheTTL),
		items:     append([]ListeningPort(nil), items...),
	}
}

func (s *PortScanner) collectRootPIDs(worktreeID string) []RootPIDEntry {
	s.mu.Lock()
	provs := append([]WorktreePIDProvider(nil), s.providers...)
	s.mu.Unlock()

	roots := make([]RootPIDEntry, 0, 4)
	seen := make(map[int]struct{}, 4)
	for _, p := range provs {
		for _, entry := range p.GetWorktreeRootPIDs(worktreeID) {
			if entry.PID <= 0 {
				continue
			}
			if _, dup := seen[entry.PID]; dup {
				continue
			}
			seen[entry.PID] = struct{}{}
			roots = append(roots, entry)
		}
	}
	return roots
}

func buildListeningPorts(
	worktreeID string,
	rawSockets []RawListeningSocket,
	pidToTerm map[int]*string,
) []ListeningPort {
	type dedupKey struct {
		pid  int
		host string
		port int
	}
	dedup := make(map[dedupKey]ListeningPort, len(rawSockets))
	for _, item := range rawSockets {
		termID, owned := pidToTerm[item.PID]
		if !owned || item.Port < 1 || item.Port > 65535 {
			continue
		}
		k := dedupKey{pid: item.PID, host: item.Host, port: item.Port}
		if _, exists := dedup[k]; exists {
			continue
		}
		dedup[k] = ListeningPort{
			Port:        item.Port,
			Host:        item.Host,
			PID:         item.PID,
			ProcessName: item.ProcessName,
			URL:         BuildPortURL(item.Host, item.Port),
			WorktreeID:  worktreeID,
			TerminalID:  termID,
		}
	}
	out := make([]ListeningPort, 0, len(dedup))
	for _, v := range dedup {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].PID < out[j].PID
	})
	return out
}

// BuildPortURL formats a listening host/port pair as an openable http(s) URL.
func BuildPortURL(host string, port int) string {
	scheme := "http"
	if port == 443 {
		scheme = "https"
	}
	stripped := strings.TrimSpace(host)
	if strings.HasPrefix(stripped, "[") && strings.HasSuffix(stripped, "]") {
		stripped = stripped[1 : len(stripped)-1]
	}
	if idx := strings.IndexByte(stripped, '%'); idx >= 0 {
		stripped = stripped[:idx]
	}
	if isUnspecifiedHost(stripped) {
		return fmt.Sprintf("%s://localhost:%d", scheme, port)
	}
	if strings.ContainsRune(stripped, ':') {
		return fmt.Sprintf("%s://[%s]:%d", scheme, stripped, port)
	}
	return fmt.Sprintf("%s://%s:%d", scheme, stripped, port)
}

func isUnspecifiedHost(host string) bool {
	if host == "" || host == "*" || strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsUnspecified()
}

// ParseLsofOutput parses both machine-readable `lsof -F pcn` and table output.
func ParseLsofOutput(output string) []RawListeningSocket {
	rawLines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	first := lines[0]
	if len(first) >= 2 && first[0] == 'p' && isDigitsOnly(first[1:]) {
		return parseLsofFieldFormat(lines)
	}
	out := make([]RawListeningSocket, 0, len(lines))
	for _, l := range lines {
		if sock, ok := parseLsofTableLine(l); ok {
			out = append(out, sock)
		}
	}
	return out
}

func parseLsofFieldFormat(lines []string) []RawListeningSocket {
	var results []RawListeningSocket
	curPID := 0
	curCmd := ""
	for _, line := range lines {
		tag, val := line[0], line[1:]
		switch tag {
		case 'p':
			if pid, err := strconv.Atoi(val); err == nil && pid > 0 {
				curPID = pid
			} else {
				curPID = 0
			}
			curCmd = ""
		case 'c':
			curCmd = strings.TrimSpace(val)
		case 'n':
			if curPID <= 0 {
				continue
			}
			if host, port, ok := parseHostPortToken(val); ok {
				results = append(results, RawListeningSocket{
					PID:         curPID,
					ProcessName: curCmd,
					Host:        host,
					Port:        port,
				})
			}
		}
	}
	return results
}

func parseLsofTableLine(line string) (RawListeningSocket, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "COMMAND ") || !strings.Contains(strings.ToUpper(trimmed), "(LISTEN)") {
		return RawListeningSocket{}, false
	}
	parts := strings.Fields(trimmed)
	if len(parts) < 9 {
		return RawListeningSocket{}, false
	}
	pid, err := strconv.Atoi(parts[1])
	if err != nil || pid < 1 {
		return RawListeningSocket{}, false
	}
	var addrTok string
	for i := len(parts) - 1; i >= 2; i-- {
		if !strings.EqualFold(parts[i], "(LISTEN)") && strings.ContainsRune(parts[i], ':') {
			addrTok = parts[i]
			break
		}
	}
	if addrTok == "" {
		return RawListeningSocket{}, false
	}
	host, port, ok := parseHostPortToken(addrTok)
	if !ok {
		return RawListeningSocket{}, false
	}
	return RawListeningSocket{
		PID:         pid,
		ProcessName: unescapeLsofCommand(parts[0]),
		Host:        host,
		Port:        port,
	}, true
}

func parseHostPortToken(raw string) (string, int, bool) {
	cleaned := strings.TrimSpace(listenSuffixRe.ReplaceAllString(strings.TrimSpace(raw), ""))
	if cleaned == "" || strings.Contains(cleaned, "->") {
		return "", 0, false
	}
	var hostPart, portPart string
	if strings.HasPrefix(cleaned, "[") {
		idx := strings.Index(cleaned, "]:")
		if idx <= 1 {
			return "", 0, false
		}
		hostPart = cleaned[1:idx]
		portPart = cleaned[idx+2:]
	} else if idx := strings.LastIndexByte(cleaned, ':'); idx >= 0 {
		hostPart = cleaned[:idx]
		portPart = cleaned[idx+1:]
	} else {
		return "", 0, false
	}
	if !isDigitsOnly(portPart) {
		return "", 0, false
	}
	port, err := strconv.Atoi(portPart)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	host := strings.TrimSpace(hostPart)
	if host == "" {
		host = "*"
	}
	if strings.ContainsAny(host, `/\ `+"\t") {
		return "", 0, false
	}
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	return host, port, true
}

func unescapeLsofCommand(name string) string {
	return lsofHexEscapeRe.ReplaceAllStringFunc(name, func(m string) string {
		if len(m) != 4 {
			return m
		}
		v, err := strconv.ParseUint(m[2:], 16, 8)
		if err != nil {
			return m
		}
		return string(rune(v))
	})
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sortedPIDKeys(m map[int]*string) []int {
	out := make([]int, 0, len(m))
	for pid := range m {
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
}

func chunkInts(values []int, batchSize int) [][]int {
	if batchSize <= 0 {
		batchSize = defaultPIDBatchSize
	}
	var out [][]int
	for i := 0; i < len(values); i += batchSize {
		end := min(i+batchSize, len(values))
		out = append(out, values[i:end])
	}
	return out
}

func joinIntCSV(values []int) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ",")
}
