package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LunaY77/ello/cli/internal/clictx"
)

const doctorLogRecentWindow = 10 * time.Minute

// DoctorLogFileReport summarizes the existence, size, and permission posture
// of a local JSONL log file.
type DoctorLogFileReport struct {
	Exists    bool   `json:"exists"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	Mode      string `json:"mode,omitempty"`
	ModeOK    bool   `json:"mode_ok"`
}

// DoctorLogOTLPReport reports remote OTLP log shipping configuration readiness
// without ever printing secret tokens or headers.
type DoctorLogOTLPReport struct {
	Configured     bool   `json:"configured"`
	Status         string `json:"status"`
	EndpointEnv    string `json:"endpoint_env,omitempty"`
	AuthConfigured bool   `json:"auth_configured"`
}

// DoctorLogHealthReport captures local log directory health, disk footprint,
// active file permissions, remote OTLP readiness, and recent 10-minute error
// and panic totals for `ello doctor`.
type DoctorLogHealthReport struct {
	Status          string              `json:"status"`
	LogDir          string              `json:"log_dir,omitempty"`
	DirExists       bool                `json:"dir_exists"`
	DirMode         string              `json:"dir_mode,omitempty"`
	DirModeOK       bool                `json:"dir_mode_ok"`
	TotalBytes      int64               `json:"total_bytes"`
	FileCount       int                 `json:"file_count"`
	ServerLog       DoctorLogFileReport `json:"server_log"`
	ErrorLog        DoctorLogFileReport `json:"error_log"`
	OTLP            DoctorLogOTLPReport `json:"otlp"`
	RecentErrors10m int                 `json:"recent_errors_10m"`
	RecentPanics10m int                 `json:"recent_panics_10m"`
	Warnings        []string            `json:"warnings,omitempty"`
	Hint            string              `json:"hint,omitempty"`
}

func evaluateDoctorLogHealth(dataDir string, hostRestricted bool, now time.Time) (DoctorLogHealthReport, DiagnosticCheck) {
	otlpReport := inspectDoctorOTLPLogConfig()
	if hostRestricted {
		report := DoctorLogHealthReport{
			Status:    "skipped",
			DirModeOK: true,
			OTLP:      otlpReport,
		}
		return report, DiagnosticCheck{
			Name:   "log_health",
			OK:     true,
			Status: "skipped",
			Detail: "skipped in host-restricted scope (host logs require host credentials)",
		}
	}

	rawLogDir := resolveLogDir(dataDir)
	absLogDir, err := clictx.AssertSafeLocalDir(rawLogDir, false)
	if err != nil {
		report := DoctorLogHealthReport{
			Status: "fail",
			LogDir: rawLogDir,
			OTLP:   otlpReport,
			Hint:   "Set ELLO_LOG_DIR or --data-dir to a safe local directory without symlinks or traversal.",
		}
		return report, DiagnosticCheck{
			Name:   "log_health",
			OK:     false,
			Status: "fail",
			Detail: err.Error(),
			Hint:   report.Hint,
		}
	}

	serverLogPath := filepath.Join(absLogDir, defaultServerLogFile)
	errorLogPath := filepath.Join(absLogDir, defaultErrorLogFile)
	report := DoctorLogHealthReport{
		Status: "ok",
		LogDir: absLogDir,
		ServerLog: DoctorLogFileReport{
			Path:   serverLogPath,
			ModeOK: true,
		},
		ErrorLog: DoctorLogFileReport{
			Path:   errorLogPath,
			ModeOK: true,
		},
		OTLP: otlpReport,
	}

	dirFI, statErr := os.Lstat(absLogDir)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			report.DirModeOK = true
			detail := fmt.Sprintf("dir=%s (not created yet) total_bytes=0 otlp=%s recent_errors_10m=0 recent_panics_10m=0", absLogDir, otlpReport.Status)
			return report, DiagnosticCheck{
				Name:   "log_health",
				OK:     true,
				Status: "ok",
				Detail: detail,
			}
		}
		report.Status = "fail"
		return report, DiagnosticCheck{
			Name:   "log_health",
			OK:     false,
			Status: "fail",
			Detail: statErr.Error(),
		}
	}
	if err := clictx.AssertNotReparseOrSymlink(absLogDir, dirFI); err != nil {
		report.Status = "fail"
		return report, DiagnosticCheck{
			Name:   "log_health",
			OK:     false,
			Status: "fail",
			Detail: err.Error(),
		}
	}
	if !dirFI.IsDir() {
		report.Status = "fail"
		return report, DiagnosticCheck{
			Name:   "log_health",
			OK:     false,
			Status: "fail",
			Detail: "log directory path is not a directory: " + absLogDir,
		}
	}

	report.DirExists = true
	dirModeOK, dirModeDesc := clictx.CheckLogDirPermissions(dirFI)
	report.DirMode = dirModeDesc
	report.DirModeOK = dirModeOK

	var (
		warnings []string
		hints    []string
	)
	if !dirModeOK {
		warnings = append(warnings, fmt.Sprintf("log directory permissions are wider than expected: %s (%s)", dirModeDesc, absLogDir))
		hints = append(hints, fmt.Sprintf("Tighten log directory permissions: chmod 0700 %s", absLogDir))
	}

	entries, readErr := os.ReadDir(absLogDir)
	if readErr != nil {
		report.Status = "fail"
		return report, DiagnosticCheck{
			Name:   "log_health",
			OK:     false,
			Status: "fail",
			Detail: readErr.Error(),
		}
	}

	var (
		errorStreamFiles  []string
		serverStreamFiles []string
		permissiveFiles   []string
	)
	for _, entry := range entries {
		name := entry.Name()
		isServer := isLogStreamFilename(name, defaultServerLogPrefix)
		isError := isLogStreamFilename(name, defaultErrorLogPrefix)
		if !isServer && !isError {
			continue
		}
		fullPath := filepath.Join(absLogDir, name)
		fi, fErr := os.Lstat(fullPath)
		if fErr != nil {
			if errors.Is(fErr, os.ErrNotExist) {
				continue
			}
			report.Status = "fail"
			return report, DiagnosticCheck{
				Name:   "log_health",
				OK:     false,
				Status: "fail",
				Detail: fErr.Error(),
			}
		}
		if err := clictx.AssertNotReparseOrSymlink(fullPath, fi); err != nil {
			report.Status = "fail"
			return report, DiagnosticCheck{
				Name:   "log_health",
				OK:     false,
				Status: "fail",
				Detail: fmt.Sprintf("unsafe log file %s: %v", fullPath, err),
			}
		}
		if !fi.Mode().IsRegular() {
			report.Status = "fail"
			return report, DiagnosticCheck{
				Name:   "log_health",
				OK:     false,
				Status: "fail",
				Detail: "log file is not a regular file: " + fullPath,
			}
		}

		report.TotalBytes += fi.Size()
		report.FileCount++

		modeOK, modeDesc := clictx.CheckLogFilePermissions(fi)
		if !modeOK {
			permissiveFiles = append(permissiveFiles, fmt.Sprintf("%s (%s)", name, modeDesc))
		}
		if name == defaultServerLogFile {
			report.ServerLog = DoctorLogFileReport{
				Exists:    true,
				Path:      fullPath,
				SizeBytes: fi.Size(),
				Mode:      modeDesc,
				ModeOK:    modeOK,
			}
		}
		if name == defaultErrorLogFile {
			report.ErrorLog = DoctorLogFileReport{
				Exists:    true,
				Path:      fullPath,
				SizeBytes: fi.Size(),
				Mode:      modeDesc,
				ModeOK:    modeOK,
			}
		}
		if isError {
			errorStreamFiles = append(errorStreamFiles, fullPath)
		} else if isServer {
			serverStreamFiles = append(serverStreamFiles, fullPath)
		}
	}

	if len(permissiveFiles) > 0 {
		warnings = append(warnings, fmt.Sprintf("log files have permissions wider than 0600: %s", strings.Join(permissiveFiles, ", ")))
		hints = append(hints, fmt.Sprintf("Tighten log file permissions: chmod 0600 %s/*.jsonl*", absLogDir))
	}

	scanTargets := errorStreamFiles
	if len(scanTargets) == 0 {
		scanTargets = serverStreamFiles
	}
	recentErrors, recentPanics := countRecentLogErrorsAndPanics(scanTargets, now.Add(-doctorLogRecentWindow))
	report.RecentErrors10m = recentErrors
	report.RecentPanics10m = recentPanics
	if recentPanics > 0 {
		warnings = append(warnings, fmt.Sprintf("detected %d panic log entries within the last 10 minutes", recentPanics))
		hints = append(hints, "Inspect recent panics offline with: ello logs --errors --since 10m")
	}

	status := "ok"
	if len(warnings) > 0 {
		status = "warn"
		report.Warnings = warnings
		report.Hint = strings.Join(hints, "; ")
	}
	report.Status = status

	detail := fmt.Sprintf(
		"dir=%s total_bytes=%d files=%d server_log=%t error_log=%t otlp=%s recent_errors_10m=%d recent_panics_10m=%d",
		absLogDir,
		report.TotalBytes,
		report.FileCount,
		report.ServerLog.Exists,
		report.ErrorLog.Exists,
		otlpReport.Status,
		report.RecentErrors10m,
		report.RecentPanics10m,
	)
	if len(warnings) > 0 {
		detail = "warn: " + strings.Join(warnings, "; ") + " | " + detail
	}
	return report, DiagnosticCheck{
		Name:   "log_health",
		OK:     true,
		Status: status,
		Detail: detail,
		Hint:   report.Hint,
	}
}

func isLogStreamFilename(name, prefix string) bool {
	if name == prefix+".jsonl" {
		return true
	}
	return strings.HasPrefix(name, prefix+"-") && (strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.gz"))
}

func inspectDoctorOTLPLogConfig() DoctorLogOTLPReport {
	endpointVars := []string{
		"ELLO_OTLP_LOGS_ENDPOINT",
		"ELLO_LOG_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"ELLO_TELEMETRY_OTLP_ENDPOINT",
	}
	authVars := []string{
		"ELLO_OTLP_BEARER_TOKEN",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS",
		"OTEL_EXPORTER_OTLP_HEADERS",
	}

	endpointEnv := ""
	for _, key := range endpointVars {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			endpointEnv = key
			break
		}
	}
	authPresent := false
	for _, key := range authVars {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			authPresent = true
			break
		}
	}
	configured := endpointEnv != ""
	status := "disabled"
	if configured {
		status = "ready"
	}
	return DoctorLogOTLPReport{
		Configured:     configured,
		Status:         status,
		EndpointEnv:    endpointEnv,
		AuthConfigured: authPresent,
	}
}

func countRecentLogErrorsAndPanics(files []string, cutoff time.Time) (recentErrors, recentPanics int) {
	for _, path := range files {
		_, _ = scanSingleLogFile(path, func(rec map[string]any) {
			rank, ok := recordLogLevelRank(clictx.MapString(rec, "level"))
			if !ok || rank < 3 {
				return
			}
			ts, ok := parseLogRecordTime(rec)
			if !ok || ts.Before(cutoff) {
				return
			}
			recentErrors++
			if isPanicLogRecord(rec, rank) {
				recentPanics++
			}
		})
	}
	return recentErrors, recentPanics
}

func isPanicLogRecord(rec map[string]any, levelRank int) bool {
	if levelRank >= 4 {
		return true
	}
	if strings.EqualFold(clictx.MapString(rec, "reason"), "panic_recovered") {
		return true
	}
	if strings.Contains(strings.ToLower(clictx.MapString(rec, "event")), "panic") {
		return true
	}
	return strings.Contains(strings.ToLower(clictx.MapString(rec, "msg")), "panic")
}
