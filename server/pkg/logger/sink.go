package logger

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

const megabyte = 1024 * 1024

// rotatingFileSink wraps lumberjack.Logger to enforce owner-only permissions
// on initial file creation and every subsequent rotation, and exposes Close
// so file handles are deterministically released on shutdown (critical on
// Windows).
type rotatingFileSink struct {
	mu           sync.Mutex
	path         string
	maxBytes     int64
	writtenSince int64
	checkedOnce  bool
	lj           *lumberjack.Logger
}

func newRotatingFileSink(logDir string, rot RotationConfig) (*rotatingFileSink, error) {
	base := strings.TrimSpace(rot.Filename)
	if base == "" || strings.ContainsAny(base, `/\`) || base == "." || base == ".." {
		return nil, fmt.Errorf("invalid log filename %q", rot.Filename)
	}
	fullPath := filepath.Join(logDir, base)
	if err := ensureSecureLogFile(fullPath); err != nil {
		return nil, err
	}
	lj := &lumberjack.Logger{
		Filename:   fullPath,
		MaxSize:    rot.MaxSizeMB,
		MaxBackups: rot.MaxBackups,
		MaxAge:     rot.MaxAgeDays,
		Compress:   !rot.DisableCompress,
	}
	var initialSize int64
	if fi, err := os.Lstat(fullPath); err == nil {
		initialSize = fi.Size()
	}
	return &rotatingFileSink{
		path:         fullPath,
		maxBytes:     int64(rot.MaxSizeMB) * megabyte,
		writtenSince: initialSize,
		lj:           lj,
	}, nil
}

// Write appends p to the underlying rotating file and verifies owner-only
// permissions on first open and across size-triggered rotations.
func (s *rotatingFileSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n, err := s.lj.Write(p)
	if err != nil {
		return n, err
	}
	rotated := s.maxBytes > 0 && s.writtenSince+int64(n) >= s.maxBytes
	if !s.checkedOnce || rotated {
		_ = tightenLogFileMode(s.path)
		s.checkedOnce = true
		if rotated {
			s.writtenSince = int64(n)
		} else {
			s.writtenSince += int64(n)
		}
	} else {
		s.writtenSince += int64(n)
	}
	return n, nil
}

// Rotate forces an immediate log rotation and tightens permissions on the
// newly opened active file.
func (s *rotatingFileSink) Rotate() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.lj.Rotate(); err != nil {
		return err
	}
	s.writtenSince = 0
	s.checkedOnce = true
	return tightenLogFileMode(s.path)
}

// Sync implements zapcore.WriteSyncer. Lumberjack writes directly to the OS
// file descriptor without an intermediate user-space buffer.
func (s *rotatingFileSink) Sync() error {
	return nil
}

// Close closes the active lumberjack file handle.
func (s *rotatingFileSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lj.Close()
}

func newJSONEncoder() zapcore.Encoder {
	return zapcore.NewJSONEncoder(baseEncoderConfig())
}

func newConsoleEncoder(format ConsoleFormat) zapcore.Encoder {
	cfg := baseEncoderConfig()
	if format == ConsoleFormatJSON {
		return zapcore.NewJSONEncoder(cfg)
	}
	return zapcore.NewConsoleEncoder(cfg)
}

func baseEncoderConfig() zapcore.EncoderConfig {
	return zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     encodeUTCTime,
		EncodeDuration: zapcore.MillisDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
}

func encodeUTCTime(t time.Time, enc zapcore.PrimitiveArrayEncoder) {
	enc.AppendString(t.UTC().Format(time.RFC3339Nano))
}

func wrapWriteSyncer(w io.Writer) zapcore.WriteSyncer {
	if ws, ok := w.(zapcore.WriteSyncer); ok {
		return zapcore.Lock(ws)
	}
	return zapcore.Lock(zapcore.AddSync(w))
}
