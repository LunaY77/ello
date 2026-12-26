package logger

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/ncruces/go-sqlite3/gormlite"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gorm.io/gorm"
	glogger "gorm.io/gorm/logger"
)

type recordingFatalHook struct {
	count int
}

func (h *recordingFatalHook) OnWrite(*zapcore.CheckedEntry, []zapcore.Field) {
	h.count++
}

func TestHertzLoggerAdapter(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	fatalHook := &recordingFatalHook{}
	core := zapcore.NewCore(newJSONEncoder(), wrapWriteSyncer(&buf), zapcore.DebugLevel)
	l := NewWithCore(core, WithZapOptions(zap.WithFatalHook(fatalHook)))

	hl := NewHertzLogger(l)

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	spanCtx, span := tp.Tracer("hertz-test").Start(context.Background(), "http.get")
	defer span.End()
	ctx := With(spanCtx, "req_id", "r_42")

	hl.Trace("h-trace")
	hl.Debug("h-debug")
	hl.Info("h-info")
	hl.Notice("h-notice")
	hl.Warn("h-warn")
	hl.Error("h-error Bearer supersecret-hertz-token-123456")
	hl.Fatal("h-fatal")
	hl.Tracef("tf-%d", 1)
	hl.Debugf("df-%d", 2)
	hl.Infof("if-%d", 3)
	hl.Noticef("nf-%d", 4)
	hl.Warnf("wf-%d", 5)
	hl.Errorf("ef-%d", 6)
	hl.Fatalf("ff-%d", 7)
	hl.CtxTracef(ctx, "ct-%d", 1)
	hl.CtxDebugf(ctx, "cd-%d", 2)
	hl.CtxInfof(ctx, "ci-%d", 3)
	hl.CtxNoticef(ctx, "cn-%d", 4)
	hl.CtxWarnf(ctx, "cw-%d", 5)
	hl.CtxErrorf(ctx, "ce-%d", 6)
	hl.CtxFatalf(ctx, "cf-%d", 7)

	// Raise Hertz threshold to Warn and verify Info is filtered out.
	hl.SetLevel(hlog.LevelWarn)
	hl.Info("filtered-info")
	hl.Warn("kept-warn")

	if strings.Contains(buf.String(), "supersecret-hertz-token-123456") {
		t.Fatalf("Hertz adapter leaked bearer token: %s", buf.String())
	}

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 22 {
		t.Fatalf("got %d hertz records, want 22", len(recs))
	}
	if fatalHook.count != 3 {
		t.Fatalf("fatalHook count = %d, want 3 (Fatal, Fatalf, CtxFatalf)", fatalHook.count)
	}
	for _, rec := range recs {
		if rec["source"] != hertzSourceTag {
			t.Fatalf("expected source=%q, got %v", hertzSourceTag, rec)
		}
		if rec["msg"] == "filtered-info" {
			t.Fatalf("SetLevel(LevelWarn) did not filter Info message")
		}
	}
	ctxRec := recs[16] // CtxInfof
	if ctxRec["req_id"] != "r_42" || ctxRec[traceIDKey] != span.SpanContext().TraceID().String() {
		t.Fatalf("CtxInfof missing ctx fields or trace_id: %v", ctxRec)
	}

	// Verify SetOutput redirects cleanly while preserving source="hertz" and redaction.
	var customBuf bytes.Buffer
	hl.SetOutput(&customBuf)
	hl.Warn("redirected Bearer another-secret-token-99999")
	if strings.Contains(customBuf.String(), "another-secret-token-99999") {
		t.Fatalf("SetOutput leaked secret: %s", customBuf.String())
	}
	redirected := parseJSONLines(t, customBuf.Bytes())
	if len(redirected) != 1 || redirected[0]["source"] != hertzSourceTag {
		t.Fatalf("unexpected SetOutput records: %v", redirected)
	}
}

type gormSampleUser struct {
	ID     uint `gorm:"primaryKey"`
	Email  string
	Secret string
}

func TestGormLoggerAdapterRealSQLiteAndBehavior(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l, err := New(Config{
		Level:         "debug",
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	// Inject deterministic clock so slow-query testing needs zero time.Sleep.
	nowTime := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	gl := NewGormLogger(l,
		WithGormClock(func() time.Time { return nowTime }),
	)

	// Open a real in-memory SQLite database via gormlite with Info log mode to
	// verify ParameterizedQueries strips literal SQL bind values via ParamsFilter.
	db, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: gl.LogMode(glogger.Info),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&gormSampleUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	const sensitiveBindValue = "plain-secret-bind-value-never-log"
	ctx := With(context.Background(), "bot_id", "bot_db")
	if err := db.WithContext(ctx).Create(&gormSampleUser{
		Email:  "alice@example.com",
		Secret: sensitiveBindValue,
	}).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Verify ErrRecordNotFound is suppressed by default (IgnoreRecordNotFoundError=true).
	var missing gormSampleUser
	findErr := db.WithContext(ctx).Where("email = ?", "missing@example.com").First(&missing).Error
	if !errors.Is(findErr, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound, got %v", findErr)
	}

	if strings.Contains(buf.String(), sensitiveBindValue) {
		t.Fatalf("GORM ParameterizedQueries leaked SQL bind value: %s", buf.String())
	}

	recs := parseJSONLines(t, buf.Bytes())
	for _, rec := range recs {
		if rec["source"] != "sqlite" {
			t.Fatalf("expected source=sqlite, got %v", rec)
		}
		if rec["level"] == "error" {
			t.Fatalf("unexpected error log (ErrRecordNotFound should be suppressed): %v", rec)
		}
	}

	// Now verify slow query WARN, non-notfound ERROR, and ErrRecordNotFound when not ignored.
	buf.Reset()
	gl.Trace(ctx, nowTime.Add(-250*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM users WHERE id = ?", 1
	}, nil)
	gl.Trace(ctx, nowTime.Add(-10*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM broken_table", -1
	}, errors.New("no such table: broken_table"))
	gl.Trace(ctx, nowTime.Add(-5*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM users WHERE id = ?", 0
	}, glogger.ErrRecordNotFound)

	traceRecs := parseJSONLines(t, buf.Bytes())
	if len(traceRecs) != 2 {
		t.Fatalf("got %d trace records, want 2 (1 slow WARN + 1 SQL ERROR, not-found suppressed): %v", len(traceRecs), traceRecs)
	}
	if traceRecs[0]["level"] != "warn" || traceRecs[0]["msg"] != "slow sql query" || traceRecs[0]["source"] != "sqlite" {
		t.Fatalf("unexpected slow query record: %v", traceRecs[0])
	}
	if traceRecs[1]["level"] != "error" || traceRecs[1]["msg"] != "sql query error" || traceRecs[1]["source"] != "sqlite" {
		t.Fatalf("unexpected sql error record: %v", traceRecs[1])
	}

	// Verify IgnoreRecordNotFound=false logs ErrRecordNotFound at ERROR.
	buf.Reset()
	glStrict := NewGormLogger(l,
		WithGormIgnoreRecordNotFound(false),
		WithGormClock(func() time.Time { return nowTime }),
	)
	glStrict.Trace(ctx, nowTime.Add(-5*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM users WHERE id = ?", 0
	}, glogger.ErrRecordNotFound)
	strictRecs := parseJSONLines(t, buf.Bytes())
	if len(strictRecs) != 1 || strictRecs[0]["level"] != "error" {
		t.Fatalf("expected ErrRecordNotFound error when IgnoreRecordNotFound=false, got %v", strictRecs)
	}

	// Verify SQL lexical scrubbing preserves ANSI double-quoted, backtick, and
	// bracket identifiers as well as line/block comments containing apostrophes,
	// while replacing all single-quoted and hex literals (including unclosed
	// trailing literals) with '?'.
	sqlCases := []struct {
		name      string
		in        string
		want      string
		forbidAll []string
	}{
		{
			name: "preserve ANSI double-quoted identifiers verbatim",
			in:   `SELECT "sessions"."id", "sessions"."title" FROM "sessions" WHERE "sessions"."bot_id" = ?`,
			want: `SELECT "sessions"."id", "sessions"."title" FROM "sessions" WHERE "sessions"."bot_id" = ?`,
		},
		{
			name:      "line comment apostrophe does not flip quote state",
			in:        "-- check user's active session\nSELECT \"id\" FROM \"sessions\" WHERE token = 'TOP_SECRET'",
			want:      "-- check user's active session\nSELECT \"id\" FROM \"sessions\" WHERE token = '?'",
			forbidAll: []string{"TOP_SECRET"},
		},
		{
			name:      "block comment and quoted identifiers with apostrophes",
			in:        "/* owner's note */ SELECT \"a\"\"b'c\", `user's_col`, [user's_col] FROM \"sessions\" WHERE secret = 'TOP_SECRET' AND raw = X'deadbeef' AND raw2 = x'01ff'",
			want:      "/* owner's note */ SELECT \"a\"\"b'c\", `user's_col`, [user's_col] FROM \"sessions\" WHERE secret = '?' AND raw = '?' AND raw2 = '?'",
			forbidAll: []string{"TOP_SECRET", "deadbeef", "01ff"},
		},
		{
			name:      "SQLite doubled single quotes and Windows trailing backslash path",
			in:        `SELECT "id" FROM "sessions" WHERE a = 'it''s hidden' AND path = 'C:\Users\alice\' AND tok = 'NEXT_SECRET'`,
			want:      `SELECT "id" FROM "sessions" WHERE a = '?' AND path = '?' AND tok = '?'`,
			forbidAll: []string{"hidden", "alice", "NEXT_SECRET"},
		},
		{
			name:      "unclosed trailing single quote fails closed",
			in:        `SELECT "id" FROM "sessions" WHERE token = 'HALF_SECRET`,
			want:      `SELECT "id" FROM "sessions" WHERE token = '?'`,
			forbidAll: []string{"HALF_SECRET"},
		},
		{
			name:      "unclosed trailing hex literal fails closed",
			in:        `SELECT "id" FROM "sessions" WHERE blob = X'DEADBEEF`,
			want:      `SELECT "id" FROM "sessions" WHERE blob = '?'`,
			forbidAll: []string{"DEADBEEF"},
		},
	}
	for _, tc := range sqlCases {
		buf.Reset()
		gl.Trace(ctx, nowTime.Add(-250*time.Millisecond), func() (string, int64) {
			return tc.in, 1
		}, nil)
		recs := parseJSONLines(t, buf.Bytes())
		if len(recs) != 1 {
			t.Fatalf("%s: got %d records, want 1", tc.name, len(recs))
		}
		gotSQL, _ := recs[0]["sql"].(string)
		if gotSQL != tc.want {
			t.Fatalf("%s:\n got: %s\nwant: %s", tc.name, gotSQL, tc.want)
		}
		for _, forbidden := range tc.forbidAll {
			if strings.Contains(gotSQL, forbidden) {
				t.Fatalf("%s: leaked %q in %q", tc.name, forbidden, gotSQL)
			}
		}
	}
}

type sampleLogValuer struct {
	val string
}

func (v sampleLogValuer) LogValue() slog.Value {
	return slog.StringValue(v.val)
}

func TestSlogHandlerBridgeTeeRedactionAndContext(t *testing.T) {
	t.Parallel()

	logDir := filepath.Join(t.TempDir(), "slog-logs")
	l, err := New(Config{
		Level:  "debug",
		LogDir: logDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	spanCtx, span := tp.Tracer("slog-test").Start(context.Background(), "slog.op")
	defer span.End()

	ctx := With(spanCtx, "bot_id", "bot_slog")
	sl := slog.New(NewSlogHandler(l)).
		With("component", "thirdparty").
		WithGroup("http").
		With("method", "POST")

	const secretHeader = "ert_0123456789abcdef0123456789abcdef"
	sl.InfoContext(ctx, "slog request",
		slog.String("Authorization", "Bearer top-secret-slog-token"),
		slog.Any("lazy", sampleLogValuer{val: "resolved-" + secretHeader}),
		slog.Group("", slog.String("inline_key", "inline_val")),
		slog.Group("empty_group"),
	)
	sl.ErrorContext(ctx, "slog failure with Bearer leaked-in-msg-123456789", slog.Int("code", 502))

	// Empty WithGroup must not leak an empty object when no attrs are logged.
	emptyGrouped := slog.New(NewSlogHandler(l).WithGroup("unused"))
	emptyGrouped.InfoContext(ctx, "no attrs under group")

	if err := l.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	serverRecs := readJSONLines(t, filepath.Join(logDir, DefaultServerLogFile))
	if len(serverRecs) != 3 {
		t.Fatalf("server log count = %d, want 3; recs=%v", len(serverRecs), serverRecs)
	}

	rec := serverRecs[0]
	if rec["source"] != slogSourceTag {
		t.Fatalf("source = %v, want %q", rec["source"], slogSourceTag)
	}
	if rec["bot_id"] != "bot_slog" || rec["component"] != "thirdparty" {
		t.Fatalf("missing ctx or WithAttrs fields: %v", rec)
	}
	if rec[traceIDKey] != span.SpanContext().TraceID().String() {
		t.Fatalf("trace_id = %v, want %q", rec[traceIDKey], span.SpanContext().TraceID().String())
	}
	httpGroup, ok := rec["http"].(map[string]any)
	if !ok {
		t.Fatalf("expected http group object, got %T (%v)", rec["http"], rec["http"])
	}
	if httpGroup["Authorization"] != RedactedPlaceholder {
		t.Fatalf("grouped Authorization = %v, want %q", httpGroup["Authorization"], RedactedPlaceholder)
	}
	if strings.Contains(httpGroup["lazy"].(string), secretHeader) {
		t.Fatalf("LogValuer secret leaked: %v", httpGroup["lazy"])
	}
	if httpGroup["inline_key"] != "inline_val" {
		t.Fatalf("inline group key missing: %v", httpGroup)
	}
	if _, hasEmpty := httpGroup["empty_group"]; hasEmpty {
		t.Fatalf("empty_group should be omitted: %v", httpGroup)
	}

	if _, hasUnused := serverRecs[2]["unused"]; hasUnused {
		t.Fatalf("unused empty WithGroup should be omitted: %v", serverRecs[2])
	}

	// Verify ERROR slog record fanned out to ello-error.jsonl with redaction.
	errorRecs := readJSONLines(t, filepath.Join(logDir, DefaultErrorLogFile))
	if len(errorRecs) != 1 {
		t.Fatalf("error log count = %d, want 1", len(errorRecs))
	}
	msg, _ := errorRecs[0]["msg"].(string)
	if strings.Contains(msg, "leaked-in-msg-123456789") {
		t.Fatalf("error slog message leaked bearer token: %q", msg)
	}
}
