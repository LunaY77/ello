// Package logger provides Ello's structured logging foundation built directly
// on go.uber.org/zap.
//
// A Logger fans records out through zapcore.NewTee to:
//   - a rotating JSONL file for general operational events (ello-server.jsonl,
//     INFO+ by default, 20 MB x 5 backups with gzip compression and 0600 mode);
//   - a dedicated rotating JSONL file for errors (ello-error.jsonl, ERROR+,
//     10 MB x 3 backups with gzip compression and 0600 mode);
//   - an optional stderr console sink for interactive debugging; and
//   - an optional OpenTelemetry OTLP/HTTP log core backed by otelzap,
//     sdk/log.BatchProcessor, and otlploghttp with netguard transport hardening.
//
// Every output sink sits behind a redacting zapcore.Core that scrubs secret
// values and sensitive field keys before serialization or network export
// without mutating caller-owned slices or maps.
//
// Business code propagates scoped attributes via copy-on-write context fields
// (With) and emits concise single-line logs (Info, WarnErr, ErrorErr, Infof,
// etc.) that automatically attach active OpenTelemetry trace_id and span_id.
// Framework adapters unify CloudWeGo Hertz (source="hertz"), GORM SQLite
// (source="sqlite", ParameterizedQueries enabled by default), and Go's log/slog
// (source="slog") onto the same pipeline, while CaptureStack offers a
// zero-allocation fixed-depth stack collector for unexpected error boundaries.
package logger
