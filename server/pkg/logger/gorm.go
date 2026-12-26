package logger

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gorm.io/gorm"
	glogger "gorm.io/gorm/logger"
)

const (
	defaultGormSource        = "sqlite"
	defaultGormSlowThreshold = 200 * time.Millisecond
)

// GormOption customizes the GORM logger adapter returned by NewGormLogger.
type GormOption func(*gormAdapter)

// WithGormSlowThreshold overrides the slow-query warning threshold (default 200ms).
func WithGormSlowThreshold(d time.Duration) GormOption {
	return func(g *gormAdapter) {
		g.slowThreshold = d
	}
}

// WithGormIgnoreRecordNotFound toggles suppression of gorm.ErrRecordNotFound
// errors in Trace (default true).
func WithGormIgnoreRecordNotFound(ignore bool) GormOption {
	return func(g *gormAdapter) {
		g.ignoreRecordNotFound = ignore
	}
}

// WithGormParameterizedQueries toggles GORM's ParamsFilter redaction of SQL
// bind arguments (default true, preventing literal query values from appearing
// in logs).
func WithGormParameterizedQueries(enabled bool) GormOption {
	return func(g *gormAdapter) {
		g.parameterizedQueries = enabled
	}
}

// WithGormLogLevel overrides the initial GORM log level (default logger.Warn).
func WithGormLogLevel(level glogger.LogLevel) GormOption {
	return func(g *gormAdapter) {
		g.logLevel = level
	}
}

// WithGormSource overrides the fixed "source" attribute (default "sqlite").
func WithGormSource(source string) GormOption {
	return func(g *gormAdapter) {
		if trimmed := strings.TrimSpace(source); trimmed != "" {
			g.source = trimmed
		}
	}
}

// WithGormClock injects a deterministic clock used to compute elapsed query
// duration in Trace (defaults to time.Now).
func WithGormClock(now func() time.Time) GormOption {
	return func(g *gormAdapter) {
		if now != nil {
			g.now = now
		}
	}
}

// gormAdapter implements both gorm/logger.Interface and gorm.ParamsFilter so
// SQL logs flow through Ello's zap pipeline with source="sqlite" and without
// interpolating literal SQL bind parameters.
type gormAdapter struct {
	target               *zap.Logger
	source               string
	slowThreshold        time.Duration
	ignoreRecordNotFound bool
	parameterizedQueries bool
	logLevel             glogger.LogLevel
	now                  func() time.Time
}

var (
	_ glogger.Interface = (*gormAdapter)(nil)
	_ gorm.ParamsFilter = (*gormAdapter)(nil)
)

// NewGormLogger adapts l to GORM's logger.Interface and gorm.ParamsFilter.
// Defaults: source="sqlite", SlowThreshold=200ms, IgnoreRecordNotFoundError=true,
// ParameterizedQueries=true, LogLevel=Warn.
func NewGormLogger(l *Logger, opts ...GormOption) glogger.Interface {
	if l == nil {
		l = Default()
	}
	g := &gormAdapter{
		source:               defaultGormSource,
		slowThreshold:        defaultGormSlowThreshold,
		ignoreRecordNotFound: true,
		parameterizedQueries: true,
		logLevel:             glogger.Warn,
		now:                  time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	g.target = l.base.With(zap.String("source", g.source)).WithOptions(zap.AddCallerSkip(2))
	return g
}

// LogMode returns a shallow copy configured with level so concurrent callers
// sharing a DB logger never race.
func (g *gormAdapter) LogMode(level glogger.LogLevel) glogger.Interface {
	cloned := *g
	cloned.logLevel = level
	return &cloned
}

// ParamsFilter implements gorm.ParamsFilter. When ParameterizedQueries is
// enabled (the default), it strips SQL bind parameters before GORM constructs
// log strings so user data and secrets never leak into query logs.
func (g *gormAdapter) ParamsFilter(_ context.Context, sql string, params ...any) (string, []any) {
	if g.parameterizedQueries {
		return sql, nil
	}
	return sql, params
}

// Info logs a GORM informational message when LogLevel >= Info.
func (g *gormAdapter) Info(ctx context.Context, msg string, data ...any) {
	if g.logLevel < glogger.Info {
		return
	}
	g.write(ctx, zapcore.InfoLevel, fmt.Sprintf(msg, data...), nil)
}

// Warn logs a GORM warning message when LogLevel >= Warn.
func (g *gormAdapter) Warn(ctx context.Context, msg string, data ...any) {
	if g.logLevel < glogger.Warn {
		return
	}
	g.write(ctx, zapcore.WarnLevel, fmt.Sprintf(msg, data...), nil)
}

// Error logs a GORM error message when LogLevel >= Error.
func (g *gormAdapter) Error(ctx context.Context, msg string, data ...any) {
	if g.logLevel < glogger.Error {
		return
	}
	g.write(ctx, zapcore.ErrorLevel, fmt.Sprintf(msg, data...), nil)
}

// Trace logs SQL execution errors (suppressing ErrRecordNotFound when
// IgnoreRecordNotFoundError is enabled), slow queries exceeding SlowThreshold
// at WARN, and routine queries at INFO when LogLevel >= Info.
func (g *gormAdapter) Trace(ctx context.Context, begin time.Time, fc func() (sql string, rowsAffected int64), err error) {
	if g.logLevel <= glogger.Silent {
		return
	}
	elapsed := max(g.now().Sub(begin), 0)
	elapsedMS := float64(elapsed.Microseconds()) / 1000.0

	switch {
	case err != nil && g.logLevel >= glogger.Error && (!errors.Is(err, glogger.ErrRecordNotFound) || !g.ignoreRecordNotFound):
		sql, rows := fc()
		g.write(ctx, zapcore.ErrorLevel, "sql query error", err,
			zap.String("sql", g.sanitizeSQL(sql)),
			zap.Int64("rows", rows),
			zap.Float64("elapsed_ms", elapsedMS),
		)
	case g.slowThreshold > 0 && elapsed > g.slowThreshold && g.logLevel >= glogger.Warn:
		sql, rows := fc()
		g.write(ctx, zapcore.WarnLevel, "slow sql query", nil,
			zap.String("sql", g.sanitizeSQL(sql)),
			zap.Int64("rows", rows),
			zap.Float64("elapsed_ms", elapsedMS),
			zap.Float64("slow_threshold_ms", float64(g.slowThreshold.Microseconds())/1000.0),
		)
	case g.logLevel >= glogger.Info:
		sql, rows := fc()
		g.write(ctx, zapcore.InfoLevel, "sql query", nil,
			zap.String("sql", g.sanitizeSQL(sql)),
			zap.Int64("rows", rows),
			zap.Float64("elapsed_ms", elapsedMS),
		)
	}
}

func (g *gormAdapter) sanitizeSQL(sql string) string {
	if !g.parameterizedQueries {
		return sql
	}
	return scrubSQLStringLiterals(sql)
}

// scrubSQLStringLiterals runs a lightweight SQL lexical pass that replaces only
// single-quoted string literals ('...') and hex blob literals (X'...' / x'...')
// with '?' while preserving comments (-- ...\n, /* ... */) and quoted SQL
// identifiers ("...", `...`, [...]) verbatim. Skipping comments and identifiers
// prevents embedded apostrophes (such as "-- user's note" or `user's_col`) from
// flipping single-quote state and leaking subsequent string literals. Unclosed
// trailing single-quoted literals fail closed by emitting '?' through EOF.
func scrubSQLStringLiterals(sql string) string {
	if !strings.ContainsRune(sql, '\'') {
		return sql
	}
	n := len(sql)
	var b strings.Builder
	b.Grow(n)

	for i := 0; i < n; {
		ch := sql[i]

		// Line comment: -- ... until newline or EOF.
		if ch == '-' && i+1 < n && sql[i+1] == '-' {
			end := i + 2
			for end < n && sql[end] != '\n' {
				end++
			}
			if end < n {
				end++ // include '\n'
			}
			b.WriteString(sql[i:end])
			i = end
			continue
		}

		// Block comment: /* ... */ until closing delimiter or EOF.
		if ch == '/' && i+1 < n && sql[i+1] == '*' {
			end := i + 2
			for end+1 < n && (sql[end] != '*' || sql[end+1] != '/') {
				end++
			}
			if end+1 < n {
				end += 2
			} else {
				end = n
			}
			b.WriteString(sql[i:end])
			i = end
			continue
		}

		// ANSI double-quoted ("...") or backtick-quoted (`...`) identifiers with
		// doubled-delimiter escapes preserved verbatim.
		if ch == '"' || ch == '`' {
			end := scanQuotedIdentifier(sql, i, ch)
			b.WriteString(sql[i:end])
			i = end
			continue
		}

		// SQLite / T-SQL square-bracket identifier ([...]) preserved verbatim.
		if ch == '[' {
			end := i + 1
			for end < n && sql[end] != ']' {
				end++
			}
			if end < n {
				end++
			}
			b.WriteString(sql[i:end])
			i = end
			continue
		}

		// SQL hex blob literal (X'...' or x'...') when not part of an identifier.
		if (ch == 'X' || ch == 'x') && i+1 < n && sql[i+1] == '\'' && (i == 0 || !isSQLIdentChar(sql[i-1])) {
			b.WriteString("'?'")
			i = scanSingleQuotedLiteralEnd(sql, i+1)
			continue
		}

		// Single-quoted SQL string literal ('...'): scrub to '?'.
		if ch == '\'' {
			b.WriteString("'?'")
			i = scanSingleQuotedLiteralEnd(sql, i)
			continue
		}

		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func scanQuotedIdentifier(sql string, start int, delim byte) int {
	n := len(sql)
	for i := start + 1; i < n; i++ {
		if sql[i] == delim {
			if i+1 < n && sql[i+1] == delim {
				i++ // doubled escape inside identifier
				continue
			}
			return i + 1
		}
	}
	// Unclosed identifier: copy conservatively through EOF without flipping
	// single-quote state.
	return n
}

func scanSingleQuotedLiteralEnd(sql string, quotePos int) int {
	n := len(sql)
	for i := quotePos + 1; i < n; i++ {
		if sql[i] == '\\' && i+1 < n && (sql[i+1] == '\\' || sql[i+1] == '\'') {
			i++
			continue
		}
		if sql[i] == '\'' {
			if i+1 < n && sql[i+1] == '\'' {
				i++
				continue
			}
			return i + 1
		}
	}
	// Unclosed single-quoted literal: fail closed through EOF so trailing
	// plaintext is never emitted.
	return n
}

func isSQLIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '$'
}

func (g *gormAdapter) write(ctx context.Context, lvl zapcore.Level, msg string, err error, extra ...zap.Field) {
	if !g.target.Core().Enabled(lvl) {
		return
	}
	fields := collectCallFields(ctx, err, nil, extra...)
	if ce := g.target.Check(lvl, msg); ce != nil {
		ce.Write(fields...)
	}
}
