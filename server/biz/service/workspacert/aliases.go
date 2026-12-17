package workspacert

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	wsfiles "github.com/LunaY77/ello/server/biz/service/workspacert/files"
	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	wswb "github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
)

// Transition aliases re-exporting workspacert sub-package symbols so external
// wiring packages (biz/app, biz/handler/agentbridge, biz/handler/realtime,
// tests/integration) continue to compile cleanly without edits.

// Constants re-exported from workspacert sub-packages.
const (
	DefaultMaxFileBytes           = wsfiles.DefaultMaxFileBytes
	DefaultPreviewBytes           = wsfiles.DefaultPreviewBytes
	DefaultTreeDepth              = wsfiles.DefaultTreeDepth
	MaxTreeDepth                  = wsfiles.MaxTreeDepth
	DefaultMaxTreeEntries         = wsfiles.DefaultMaxTreeEntries
	MaxTreeEntries                = wsfiles.MaxTreeEntries
	MaxDeleteNodes                = wsfiles.MaxDeleteNodes
	DefaultGitIgnoreTimeout       = wsfiles.DefaultGitIgnoreTimeout
	BinarySniffBytes              = wsfiles.BinarySniffBytes
	DefaultSearchLimit            = wsfiles.DefaultSearchLimit
	MaxSearchLimit                = wsfiles.MaxSearchLimit
	MaxSearchQueryLength          = wsfiles.MaxSearchQueryLength
	DefaultMaxConcurrentSearches  = wsfiles.DefaultMaxConcurrentSearches
	DefaultMaxConcurrentPerWT     = wsfiles.DefaultMaxConcurrentPerWT
	DefaultRGMaxCount             = wsfiles.DefaultRGMaxCount
	DefaultSearchTimeout          = wsfiles.DefaultSearchTimeout
	DefaultMaxSearchOutputBytes   = wsfiles.DefaultMaxSearchOutputBytes
	DefaultMaxSearchLineChars     = wsfiles.DefaultMaxSearchLineChars
	DefaultMaxScannedFiles        = wsfiles.DefaultMaxScannedFiles
	DefaultCommentsLimit          = wsfiles.DefaultCommentsLimit
	MaxCommentsLimit              = wsfiles.MaxCommentsLimit
	MaxBatchSendIDs               = wsfiles.MaxBatchSendIDs
	SearchModeNames               = wsfiles.SearchModeNames
	SearchModeContents            = wsfiles.SearchModeContents
	SearchEngineRG                = wsfiles.SearchEngineRG
	SearchEngineGo                = wsfiles.SearchEngineGo
	PrefixTerminal                = wsterm.PrefixTerminal
	DefaultPortCacheTTL           = wsports.DefaultCacheTTL
	DefaultPortScanTimeout        = wsports.DefaultScanTimeout
	DefaultAckWaitTimeout         = wswb.DefaultAckWaitTimeout
	DefaultWorkbenchProbeInterval = wswb.DefaultProbeInterval
	MaxAckHistory                 = wswb.MaxAckHistory
	MaxTailErrorLines             = wswb.MaxTailErrorLines
)

// Type aliases for workspacert/files, workspacert/terminal, workspacert/ports,
// and workspacert/workbench.
type (
	// ChangeEventHook aliases files.ChangeEventHook.
	ChangeEventHook = wsfiles.ChangeEventHook
	// GlobalEventPublisher aliases files.GlobalEventPublisher.
	GlobalEventPublisher = wsfiles.GlobalEventPublisher
	// TreeNode aliases files.TreeNode.
	TreeNode = wsfiles.TreeNode
	// TreeResponse aliases files.TreeResponse.
	TreeResponse = wsfiles.TreeResponse
	// FileContentResponse aliases files.FileContentResponse.
	FileContentResponse = wsfiles.FileContentResponse
	// DirectoryCreateResponse aliases files.DirectoryCreateResponse.
	DirectoryCreateResponse = wsfiles.DirectoryCreateResponse
	// RenamePathResponse aliases files.RenamePathResponse.
	RenamePathResponse = wsfiles.RenamePathResponse
	// GetTreeInput aliases files.GetTreeInput.
	GetTreeInput = wsfiles.GetTreeInput
	// ReadFileInput aliases files.ReadFileInput.
	ReadFileInput = wsfiles.ReadFileInput
	// WriteFileInput aliases files.WriteFileInput.
	WriteFileInput = wsfiles.WriteFileInput
	// CreateFileInput aliases files.CreateFileInput.
	CreateFileInput = wsfiles.CreateFileInput
	// CreateDirInput aliases files.CreateDirInput.
	CreateDirInput = wsfiles.CreateDirInput
	// RenamePathInput aliases files.RenamePathInput.
	RenamePathInput = wsfiles.RenamePathInput
	// DeletePathInput aliases files.DeletePathInput.
	DeletePathInput = wsfiles.DeletePathInput
	// IgnoreCandidate aliases files.IgnoreCandidate.
	IgnoreCandidate = wsfiles.IgnoreCandidate
	// ContainedPath aliases files.ContainedPath.
	ContainedPath = wsfiles.ContainedPath
	// LogicalNoFollowTarget aliases files.LogicalNoFollowTarget.
	LogicalNoFollowTarget = wsfiles.LogicalNoFollowTarget
	// FileServiceConfig aliases files.FileServiceConfig.
	FileServiceConfig = wsfiles.FileServiceConfig
	// FileService aliases files.FileService.
	FileService = wsfiles.FileService
	// SearchMode aliases files.SearchMode.
	SearchMode = wsfiles.SearchMode
	// SearchEngine aliases files.SearchEngine.
	SearchEngine = wsfiles.SearchEngine
	// SearchSubmatch aliases files.SearchSubmatch.
	SearchSubmatch = wsfiles.SearchSubmatch
	// SearchMatchItem aliases files.SearchMatchItem.
	SearchMatchItem = wsfiles.SearchMatchItem
	// SearchInput aliases files.SearchInput.
	SearchInput = wsfiles.SearchInput
	// SearchResponse aliases files.SearchResponse.
	SearchResponse = wsfiles.SearchResponse
	// SearchServiceConfig aliases files.SearchServiceConfig.
	SearchServiceConfig = wsfiles.SearchServiceConfig
	// SearchService aliases files.SearchService.
	SearchService = wsfiles.SearchService
	// AnnotationRect aliases files.AnnotationRect.
	AnnotationRect = wsfiles.AnnotationRect
	// AnnotationAnchor aliases files.AnnotationAnchor.
	AnnotationAnchor = wsfiles.AnnotationAnchor
	// CodeCommentView aliases files.CodeCommentView.
	CodeCommentView = wsfiles.CodeCommentView
	// ListCodeCommentsInput aliases files.ListCodeCommentsInput.
	ListCodeCommentsInput = wsfiles.ListCodeCommentsInput
	// CodeCommentListResponse aliases files.CodeCommentListResponse.
	CodeCommentListResponse = wsfiles.CodeCommentListResponse
	// CreateCodeCommentInput aliases files.CreateCodeCommentInput.
	CreateCodeCommentInput = wsfiles.CreateCodeCommentInput
	// UpdateCodeCommentInput aliases files.UpdateCodeCommentInput.
	UpdateCodeCommentInput = wsfiles.UpdateCodeCommentInput
	// BatchSendCodeCommentsInput aliases files.BatchSendCodeCommentsInput.
	BatchSendCodeCommentsInput = wsfiles.BatchSendCodeCommentsInput
	// BatchSendCodeCommentsResponse aliases files.BatchSendCodeCommentsResponse.
	BatchSendCodeCommentsResponse = wsfiles.BatchSendCodeCommentsResponse
	// CodeCommentService aliases files.CodeCommentService.
	CodeCommentService = wsfiles.CodeCommentService
	// CodeCommentServiceConfig aliases files.CodeCommentServiceConfig.
	CodeCommentServiceConfig = wsfiles.CodeCommentServiceConfig
	// FsPathChange aliases files.FsPathChange.
	FsPathChange = wsfiles.FsPathChange
	// FsChangeBatch aliases files.FsChangeBatch.
	FsChangeBatch = wsfiles.FsChangeBatch
	// FsChangeCallback aliases files.FsChangeCallback.
	FsChangeCallback = wsfiles.FsChangeCallback
	// WatcherBridgeConfig aliases files.WatcherBridgeConfig.
	WatcherBridgeConfig = wsfiles.WatcherBridgeConfig
	// WatcherBridge aliases files.WatcherBridge.
	WatcherBridge = wsfiles.WatcherBridge

	// WorktreePIDProvider aliases terminal.WorktreePIDProvider.
	WorktreePIDProvider = wsterm.WorktreePIDProvider
	// RootPIDEntry aliases terminal.RootPIDEntry.
	RootPIDEntry = wsterm.RootPIDEntry
	// ForegroundProcessInfo aliases terminal.ForegroundProcessInfo.
	ForegroundProcessInfo = wsterm.ForegroundProcessInfo
	// TerminalProcessMetadata aliases terminal.ProcessMetadata.
	TerminalProcessMetadata = wsterm.ProcessMetadata
	// TerminalSnapshot aliases terminal.Snapshot.
	TerminalSnapshot = wsterm.Snapshot
	// CreateTerminalInput aliases terminal.CreateInput.
	CreateTerminalInput = wsterm.CreateInput
	// TerminalListResponse aliases terminal.ListResponse.
	TerminalListResponse = wsterm.ListResponse
	// DeleteTerminalResponse aliases terminal.DeleteResponse.
	DeleteTerminalResponse = wsterm.DeleteResponse
	// SignalTerminalResponse aliases terminal.SignalResponse.
	SignalTerminalResponse = wsterm.SignalResponse
	// ManagedTerminal aliases terminal.ManagedTerminal.
	ManagedTerminal = wsterm.ManagedTerminal
	// TerminalServiceConfig aliases terminal.ServiceConfig.
	TerminalServiceConfig = wsterm.ServiceConfig
	// TerminalService aliases terminal.Service.
	TerminalService = wsterm.Service
	// CredentialFilter aliases terminal.CredentialFilter.
	CredentialFilter = wsterm.CredentialFilter
	// CredentialFilterConfig aliases terminal.CredentialFilterConfig.
	CredentialFilterConfig = wsterm.CredentialFilterConfig

	// ListeningPort aliases ports.ListeningPort.
	ListeningPort = wsports.ListeningPort
	// ListeningPortListResponse aliases ports.ListeningPortListResponse.
	ListeningPortListResponse = wsports.ListeningPortListResponse
	// RawListeningSocket aliases ports.RawListeningSocket.
	RawListeningSocket = wsports.RawListeningSocket
	// CommandOutput aliases ports.CommandOutput.
	CommandOutput = wsports.CommandOutput
	// PortCommandRunner aliases ports.CommandRunner.
	PortCommandRunner = wsports.CommandRunner
	// PIDTreeResolver aliases ports.PIDTreeResolver.
	PIDTreeResolver = wsports.PIDTreeResolver
	// SocketScanner aliases ports.SocketScanner.
	SocketScanner = wsports.SocketScanner
	// PortScanConfig aliases ports.Config.
	PortScanConfig = wsports.Config
	// PortScanner aliases ports.Scanner.
	PortScanner = wsports.Scanner

	// SessionEventPublisher aliases workbench.SessionEventPublisher.
	SessionEventPublisher = wswb.SessionEventPublisher
	// WorkbenchCallerScope aliases workbench.CallerScope.
	WorkbenchCallerScope = wswb.CallerScope
	// WorkbenchAckRecord aliases workbench.AckRecord.
	WorkbenchAckRecord = wswb.AckRecord
	// SpaceTerminalRunRequest aliases workbench.SpaceTerminalRunRequest.
	SpaceTerminalRunRequest = wswb.SpaceTerminalRunRequest
	// SpaceTerminalRunResponse aliases workbench.SpaceTerminalRunResponse.
	SpaceTerminalRunResponse = wswb.SpaceTerminalRunResponse
	// SpaceBrowserOpenRequest aliases workbench.SpaceBrowserOpenRequest.
	SpaceBrowserOpenRequest = wswb.SpaceBrowserOpenRequest
	// SpaceBrowserOpenResponse aliases workbench.SpaceBrowserOpenResponse.
	SpaceBrowserOpenResponse = wswb.SpaceBrowserOpenResponse
	// SpaceFileOpenRequest aliases workbench.SpaceFileOpenRequest.
	SpaceFileOpenRequest = wswb.SpaceFileOpenRequest
	// SpaceFileOpenResponse aliases workbench.SpaceFileOpenResponse.
	SpaceFileOpenResponse = wswb.SpaceFileOpenResponse
	// SpaceStageRequest aliases workbench.SpaceStageRequest.
	SpaceStageRequest = wswb.SpaceStageRequest
	// SpaceStageResponse aliases workbench.SpaceStageResponse.
	SpaceStageResponse = wswb.SpaceStageResponse
	// WorkbenchLeaseView aliases workbench.LeaseView.
	WorkbenchLeaseView = wswb.LeaseView
	// SpaceListResponse aliases workbench.SpaceListResponse.
	SpaceListResponse = wswb.SpaceListResponse
	// SpaceCleanupRequest aliases workbench.SpaceCleanupRequest.
	SpaceCleanupRequest = wswb.SpaceCleanupRequest
	// SpaceCleanupResponse aliases workbench.SpaceCleanupResponse.
	SpaceCleanupResponse = wswb.SpaceCleanupResponse
	// WorkbenchServiceConfig aliases workbench.ServiceConfig.
	WorkbenchServiceConfig = wswb.ServiceConfig
	// WorkbenchService aliases workbench.Service.
	WorkbenchService = wswb.Service
)

// NewFileService forwards to files.NewFileService.
func NewFileService(db *dal.DBPair, cfg FileServiceConfig) *FileService {
	return wsfiles.NewFileService(db, cfg)
}

// NewSearchService forwards to files.NewSearchService.
func NewSearchService(db *dal.DBPair, cfg SearchServiceConfig) *SearchService {
	return wsfiles.NewSearchService(db, cfg)
}

// NewCodeCommentService forwards to files.NewCodeCommentService.
func NewCodeCommentService(cfg CodeCommentServiceConfig) *CodeCommentService {
	return wsfiles.NewCodeCommentService(cfg)
}

// NewWatcherBridge forwards to files.NewWatcherBridge.
func NewWatcherBridge(cfg WatcherBridgeConfig) *WatcherBridge {
	return wsfiles.NewWatcherBridge(cfg)
}

// NewTerminalService forwards to terminal.NewService.
func NewTerminalService(cfg TerminalServiceConfig) *TerminalService {
	return wsterm.NewService(cfg)
}

// NewCredentialFilter forwards to terminal.NewCredentialFilter.
func NewCredentialFilter(cfg CredentialFilterConfig) *CredentialFilter {
	return wsterm.NewCredentialFilter(cfg)
}

// NewPortScanner forwards to ports.NewScanner.
func NewPortScanner(cfg PortScanConfig) *PortScanner {
	return wsports.NewScanner(cfg)
}

// NewWorkbenchService forwards to workbench.NewService.
func NewWorkbenchService(cfg WorkbenchServiceConfig) *WorkbenchService {
	return wswb.NewService(cfg)
}

// BuildCodeCommentAnchor forwards to files.BuildCodeCommentAnchor.
func BuildCodeCommentAnchor(projectID, filePath string, startLine, endLine int64) (AnnotationAnchor, error) {
	return wsfiles.BuildCodeCommentAnchor(projectID, filePath, startLine, endLine)
}

// ComputeETag forwards to files.ComputeETag.
func ComputeETag(raw []byte) string { return wsfiles.ComputeETag(raw) }

// HashReaderETag forwards to files.HashReaderETag.
func HashReaderETag(r io.Reader) (string, error) { return wsfiles.HashReaderETag(r) }

// IsBinarySample forwards to files.IsBinarySample.
func IsBinarySample(sample []byte, isPartial bool) bool {
	return wsfiles.IsBinarySample(sample, isPartial)
}

// DetectLanguage forwards to files.DetectLanguage.
func DetectLanguage(relPath string, isBinary bool) string {
	return wsfiles.DetectLanguage(relPath, isBinary)
}

// ComputeIgnoredPaths forwards to files.ComputeIgnoredPaths.
func ComputeIgnoredPaths(ctx context.Context, rootReal string, candidates []IgnoreCandidate, timeout time.Duration) map[string]struct{} {
	return wsfiles.ComputeIgnoredPaths(ctx, rootReal, candidates, timeout)
}

// MatchLocalGitignore forwards to files.MatchLocalGitignore.
func MatchLocalGitignore(rootReal string, candidates []IgnoreCandidate) map[string]struct{} {
	return wsfiles.MatchLocalGitignore(rootReal, candidates)
}

// BuildRGContentArgs forwards to files.BuildRGContentArgs.
func BuildRGContentArgs(maxCountPerFile int, query string, caseSensitive, wholeWord bool) []string {
	return wsfiles.BuildRGContentArgs(maxCountPerFile, query, caseSensitive, wholeWord)
}

// BuildRGFileArgs forwards to files.BuildRGFileArgs.
func BuildRGFileArgs() []string { return wsfiles.BuildRGFileArgs() }

// ResolveRootReal forwards to files.ResolveRootReal.
func ResolveRootReal(root string) (string, error) { return wsfiles.ResolveRootReal(root) }

// OpenSafeRoot forwards to files.OpenSafeRoot.
func OpenSafeRoot(rootReal string) (*os.Root, error) { return wsfiles.OpenSafeRoot(rootReal) }

// ValidateWorkspaceRelSegments forwards to files.ValidateWorkspaceRelSegments.
func ValidateWorkspaceRelSegments(rawPath string, allowRoot bool) ([]string, error) {
	return wsfiles.ValidateWorkspaceRelSegments(rawPath, allowRoot)
}

// ResolveWorkspacePath forwards to files.ResolveWorkspacePath.
func ResolveWorkspacePath(root, rawRelPath string, allowRoot bool) (ContainedPath, error) {
	return wsfiles.ResolveWorkspacePath(root, rawRelPath, allowRoot)
}

// ValidateTerminalCwd forwards to terminal.ValidateTerminalCwd.
func ValidateTerminalCwd(worktreeRoot, requestedCwd string) (string, error) {
	return wsterm.ValidateTerminalCwd(worktreeRoot, requestedCwd)
}

// ResolveShell forwards to terminal.ResolveShell.
func ResolveShell(requestedShell, configDefault string) (string, error) {
	return wsterm.ResolveShell(requestedShell, configDefault)
}

// BuildShellArgs forwards to terminal.BuildShellArgs.
func BuildShellArgs(shellPath string, args []string, loginShell bool) ([]string, error) {
	return wsterm.BuildShellArgs(shellPath, args, loginShell)
}

// BuildShellCommandArgs forwards to terminal.BuildShellCommandArgs.
func BuildShellCommandArgs(shellPath, command string) []string {
	return wsterm.BuildShellCommandArgs(shellPath, command)
}

// BuildPortURL forwards to ports.BuildPortURL.
func BuildPortURL(host string, port int) string { return wsports.BuildPortURL(host, port) }

// ParseLsofOutput forwards to ports.ParseLsofOutput.
func ParseLsofOutput(output string) []RawListeningSocket { return wsports.ParseLsofOutput(output) }
