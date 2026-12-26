package middleware

import (
	"context"
	"io"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// DefaultMaxBodyBytes is the default global request body ceiling (25 MiB).
	DefaultMaxBodyBytes int64 = 25 * 1024 * 1024

	// ArtifactUploadMaxBodyBytes is the standard route-level override ceiling
	// (50 MiB) reserved for artifact upload pass-through routes without raising
	// the global 25 MiB default ceiling for regular JSON APIs.
	ArtifactUploadMaxBodyBytes int64 = 50 * 1024 * 1024
)

// RouteBodyLimit overrides the default BodyLimit ceiling for a specific HTTP
// method and route path or path prefix.
type RouteBodyLimit struct {
	// Method restricts the override to an HTTP verb (e.g. "POST"). Empty matches any method.
	Method string
	// Path matches either Hertz FullPath() or request URI path exactly.
	Path string
	// PathPrefix matches request URI path prefixes when Path is empty.
	PathPrefix string
	// MaxBytes is the maximum allowed request body size in bytes for matching routes.
	MaxBytes int64
}

// BodyLimitConfig configures global and route-level request body limits.
type BodyLimitConfig struct {
	DefaultMaxBytes int64
	RouteOverrides  []RouteBodyLimit
}

// BodyLimit enforces a global maximum request body size (defaulting to 25 MiB)
// while supporting explicit route-level overrides (such as 50 MiB for artifact
// uploads) without relaxing the global default.
func BodyLimit(cfg BodyLimitConfig) app.HandlerFunc {
	defaultMax := cfg.DefaultMaxBytes
	if defaultMax <= 0 {
		defaultMax = DefaultMaxBodyBytes
	}
	overrides := make([]RouteBodyLimit, len(cfg.RouteOverrides))
	copy(overrides, cfg.RouteOverrides)

	return func(ctx context.Context, c *app.RequestContext) {
		limit := resolveBodyLimit(c, defaultMax, overrides)
		if err := validateBodySize(c, limit); err != nil {
			WriteError(ctx, c, err)
			return
		}
		c.Next(ctx)
	}
}

func resolveBodyLimit(c *app.RequestContext, defaultMax int64, overrides []RouteBodyLimit) int64 {
	method := strings.ToUpper(string(c.Request.Header.Method()))
	reqPath := string(c.Request.URI().Path())
	fullPath := c.FullPath()

	for _, ov := range overrides {
		if ov.MaxBytes <= 0 {
			continue
		}
		if ov.Method != "" && !strings.EqualFold(ov.Method, method) {
			continue
		}
		if ov.Path != "" && (reqPath == ov.Path || fullPath == ov.Path) {
			return ov.MaxBytes
		}
		if ov.Path == "" && ov.PathPrefix != "" && strings.HasPrefix(reqPath, ov.PathPrefix) {
			return ov.MaxBytes
		}
	}
	return defaultMax
}

func validateBodySize(c *app.RequestContext, limit int64) error {
	if rawCL := strings.TrimSpace(string(c.Request.Header.Peek("Content-Length"))); rawCL != "" {
		cl, err := strconv.ParseInt(rawCL, 10, 64)
		if err != nil || cl < 0 {
			return errno.InvalidRequest.WithMessage("Invalid Content-Length header.")
		}
		if cl > limit {
			return errno.PayloadTooLarge.WithDetails(map[string]string{
				"max_bytes":      strconv.FormatInt(limit, 10),
				"content_length": strconv.FormatInt(cl, 10),
			})
		}
	}

	if c.Request.IsBodyStream() {
		stream := c.Request.BodyStream()
		if stream != nil {
			limited, err := io.ReadAll(io.LimitReader(stream, limit+1))
			if err != nil {
				c.SetConnectionClose()
				return errno.InvalidRequest.WithMessage("Failed to read request body.").WithCause(err)
			}
			if int64(len(limited)) > limit {
				c.SetConnectionClose()
				return errno.PayloadTooLarge.WithDetails(map[string]string{
					"max_bytes": strconv.FormatInt(limit, 10),
				})
			}
			c.Request.SetBody(limited)
			return nil
		}
	}

	bodyLen := int64(len(c.Request.Body()))
	if bodyLen > limit {
		return errno.PayloadTooLarge.WithDetails(map[string]string{
			"max_bytes":      strconv.FormatInt(limit, 10),
			"content_length": strconv.FormatInt(bodyLen, 10),
		})
	}
	return nil
}
