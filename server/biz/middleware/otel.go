package middleware

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	hertztracing "github.com/hertz-contrib/obs-opentelemetry/tracing"
)

// NewOTelTracing constructs the official hertz-contrib/obs-opentelemetry server
// tracer option and corresponding Hertz middleware. When no OTel SDK exporter
// is registered globally, it runs in low-overhead no-op mode.
func NewOTelTracing(opts ...hertztracing.Option) (config.Option, app.HandlerFunc) {
	tracerOpt, cfg := hertztracing.NewServerTracer(opts...)
	return tracerOpt, hertztracing.ServerMiddleware(cfg)
}

// OTelTracing returns a standalone Hertz OpenTelemetry tracing middleware using
// default tracer configuration.
func OTelTracing(opts ...hertztracing.Option) app.HandlerFunc {
	_, handler := NewOTelTracing(opts...)
	return handler
}
