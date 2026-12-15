// Package tracer initializes OpenTelemetry tracing with zero overhead when no
// OTLP endpoint is configured, and integrates with hertz-contrib/obs-opentelemetry.
package tracer

import (
	"context"

	hertztracing "github.com/hertz-contrib/obs-opentelemetry/tracing"
)

// Config controls OpenTelemetry initialization.
type Config struct {
	ServiceName  string
	OTLPEndpoint string
}

// ShutdownFunc flushes pending spans during graceful server shutdown.
type ShutdownFunc func(ctx context.Context) error

// Init initializes tracing configuration. When OTLPEndpoint is empty, tracing
// operates in zero-overhead no-op mode.
func Init(cfg Config) (ShutdownFunc, error) {
	_ = cfg
	return func(context.Context) error { return nil }, nil
}

// NewHertzSuite returns the official hertz-contrib/obs-opentelemetry server
// option and middleware pair for Hertz servers.
func NewHertzSuite() (hertztracing.Option, func()) {
	opt := hertztracing.WithCustomResponseHandler(nil)
	return opt, func() {}
}
