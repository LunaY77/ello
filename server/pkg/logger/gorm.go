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

// scrubSQLStringLiterals replaces single-quoted ('...') and double-quoted
// ("...") SQL string literals (handling doubled quote escapes while leaving
// backtick-quoted SQLite identifiers intact) with '?' / "?". This provides
// defense in depth for GORM query paths such as DB.Scan that internally swap in
// gorm/logger.Recorder (bypassing per-DB ParamsFilter) and for gormlite's
// ExplainSQL double-quoted string formatting.
func scrubSQLStringLiterals(sql string) string {
	if !strings.ContainsAny(sql, `'"`) {
		return sql
	}
	var b strings.Builder
	b.Grow(len(sql))
	var quote byte
	for i := 0; i < len(sql); i++ {
		ch := sql[i]
		if quote == 0 {
			if ch == '\'' || ch == '"' {
				quote = ch
				b.WriteByte(ch)
				b.WriteByte('?')
				b.WriteByte(ch)
				continue
			}
			b.WriteByte(ch)
			continue
		}
		if ch == quote {
			if i+1 < len(sql) && sql[i+1] == quote {
				i++
				continue
			}
			quote = 0
		}
	}
	return b.String()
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
