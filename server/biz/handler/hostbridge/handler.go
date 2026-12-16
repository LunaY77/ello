// Package hostbridge provides thin Hertz HTTP and WebSocket handlers for
// multi-host discovery, remote execution artifact uploads, and the bidirectional
// JSON-RPC 2.0 HostBridge channel.
package hostbridge

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ArtifactUploadRoutePath is the canonical Hertz route template for remote
// execution artifact uploads.
const ArtifactUploadRoutePath = "/v1/hosts/:host_id/artifacts"

// ArtifactBodyLimitOverride returns the route-level 50 MiB body limit override
// for POST /v1/hosts/:host_id/artifacts without relaxing the global 25 MiB cap.
func ArtifactBodyLimitOverride() mw.RouteBodyLimit {
	return mw.RouteBodyLimit{
		Method:   http.MethodPost,
		Path:     ArtifactUploadRoutePath,
		MaxBytes: mw.ArtifactUploadMaxBodyBytes,
	}
}

// Config configures the thin HostBridge Hertz Handler via explicit dependency injection.
type Config struct {
	Bridge        *svc.Bridge
	Verifier      mw.TokenVerifier
	DrainChecker  mw.DrainChecker
	ArtifactsRoot string
}

// Handler wires GET /v1/hosts, POST /v1/hosts/:host_id/artifacts, and
// GET /v1/hosts/bridge (WebSocket) to the hostbridge domain service.
type Handler struct {
	bridge        *svc.Bridge
	verifier      mw.TokenVerifier
	drainChecker  mw.DrainChecker
	artifactsRoot string
	wsConnSeq     atomic.Uint64
}

// NewHandler constructs a thin HostBridge Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		bridge:        cfg.Bridge,
		verifier:      cfg.Verifier,
		drainChecker:  cfg.DrainChecker,
		artifactsRoot: strings.TrimSpace(cfg.ArtifactsRoot),
	}
}

// RegisterRoutes mounts all HostBridge HTTP and WebSocket routes onto r.
// HTTP routes apply mw.Auth (with drain enforcement) when Verifier is configured;
// the WebSocket route authenticates inside the upgrade handler so rejected
// connections receive deterministic 4401/4403/1001 close frames.
func (h *Handler) RegisterRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	httpChain := make([]app.HandlerFunc, 0, len(extraMW)+2)
	httpChain = append(httpChain, extraMW...)
	if h.verifier != nil {
		var opts []mw.AuthOption
		if h.drainChecker != nil {
			opts = append(opts, mw.WithDrainChecker(h.drainChecker))
		}
		httpChain = append(httpChain, mw.Auth(h.verifier, opts...))
	}

	hostsChain := make([]app.HandlerFunc, 0, len(httpChain)+2)
	hostsChain = append(hostsChain, httpChain...)
	hostsChain = append(hostsChain, mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient), h.ListHosts)

	r.GET("/v1/hosts", hostsChain...)
	r.POST(ArtifactUploadRoutePath, append(append([]app.HandlerFunc(nil), httpChain...), h.UploadArtifact)...)
	r.GET("/v1/hosts/bridge", append(append([]app.HandlerFunc(nil), extraMW...), h.WSBridgeHandler())...)
}

// ListHosts handles GET /v1/hosts, pruning stale hosts before returning the
// currently online host snapshots. Only control-plane callers (local_admin and
// ui_client) are permitted; execution nodes are rejected with 403.
func (h *Handler) ListHosts(ctx context.Context, c *app.RequestContext) {
	if h.bridge == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("HostBridge service is not configured."))
		return
	}
	if h.isDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}
	principal, ok := resolvePrincipal(ctx, c)
	if !ok {
		pack.Error(c, errno.MissingAuth)
		return
	}
	if !principal.CanManageControlPlane() {
		pack.Error(c, errno.Forbidden.WithMessage("Caller role is not permitted to list hosts."))
		return
	}
	h.bridge.PruneStaleHosts()
	items := h.bridge.Registry().ListHosts("", true)
	pack.OK(c, svc.HostListResponse{Items: items})
}

// UploadArtifact handles POST /v1/hosts/:host_id/artifacts with strict role and
// host ownership enforcement plus streaming 50 MiB persistence.
func (h *Handler) UploadArtifact(ctx context.Context, c *app.RequestContext) {
	if h.bridge == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("HostBridge service is not configured."))
		return
	}
	if h.isDraining() {
		pack.Error(c, errno.ServerDraining)
		return
	}

	principal, ok := resolvePrincipal(ctx, c)
	if !ok {
		pack.Error(c, errno.MissingAuth)
		return
	}
	if !principal.CanConnectHostBridge() {
		pack.Error(c, errno.Forbidden.WithMessage("Caller role is not permitted to upload host artifacts."))
		return
	}

	var pathParams svc.ArtifactUploadPathParams
	if err := pack.Bind(c, &pathParams); err != nil {
		pack.Error(c, err)
		return
	}
	safeHostID, err := svc.ValidateSafeHostID(pathParams.HostID)
	if err != nil {
		pack.Error(c, err)
		return
	}

	if err := h.authorizeArtifactTarget(principal, safeHostID); err != nil {
		pack.Error(c, err)
		return
	}

	maxBytes := h.bridge.Config().MaxArtifactBytes
	if err := checkContentLengthHeader(c, maxBytes, safeHostID); err != nil {
		pack.Error(c, err)
		return
	}

	remoteRoot, err := h.resolveArtifactsRoot()
	if err != nil {
		pack.Error(c, err)
		return
	}
	store, err := svc.NewArtifactStore(remoteRoot, maxBytes)
	if err != nil {
		pack.Error(c, err)
		return
	}

	bodyReader := requestBodyReader(c)
	mimeType := svc.NormalizeArtifactMimeType(string(c.Request.Header.Peek("Content-Type")))
	stored, err := store.SaveStream(ctx, safeHostID, bodyReader, mimeType, maxBytes)
	if err != nil {
		pack.Error(c, err)
		return
	}

	pack.Created(c, svc.ArtifactUploadResponse{
		ArtifactID: stored.ArtifactID,
		SHA256:     stored.SHA256,
		SizeBytes:  stored.SizeBytes,
		MimeType:   stored.MimeType,
	})
}

func (h *Handler) isDraining() bool {
	if h.bridge != nil && h.bridge.IsDraining() {
		return true
	}
	return h.drainChecker != nil && h.drainChecker.IsDraining()
}

func (h *Handler) authorizeArtifactTarget(principal *mw.Principal, safeHostID string) error {
	activeHost, exists := h.bridge.Registry().Get(safeHostID, false)
	if isNodeRole(principal.Role) {
		if principal.HostID != "" && principal.HostID != safeHostID {
			return errno.Forbidden.
				WithMessage("Execution node is not permitted to upload artifacts for this host.").
				WithDetails(map[string]string{"host_id": safeHostID})
		}
		if !exists || activeHost.DeviceID == "" || principal.DeviceID == "" || activeHost.DeviceID != principal.DeviceID {
			return errno.Forbidden.
				WithMessage("Execution node is not permitted to upload artifacts for this host.").
				WithDetails(map[string]string{"host_id": safeHostID})
		}
		return nil
	}
	if !exists {
		return errno.ResourceNotFound.WithMessage("Target host is not online.")
	}
	return nil
}

func (h *Handler) resolveArtifactsRoot() (string, error) {
	if h.artifactsRoot != "" {
		return h.artifactsRoot, nil
	}
	if h.bridge != nil && h.bridge.ArtifactsRoot() != "" {
		return h.bridge.ArtifactsRoot(), nil
	}
	baseHome := strings.TrimSpace(os.Getenv("ELLO_HOME"))
	if baseHome == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return "", errno.InternalError.WithCause(err)
		}
		baseHome = filepath.Join(homeDir, ".ello")
	}
	return filepath.Join(baseHome, "artifacts", "remote"), nil
}

func resolvePrincipal(ctx context.Context, c *app.RequestContext) (*mw.Principal, bool) {
	if p, ok := mw.PrincipalFromRequest(c); ok && p != nil {
		return p, true
	}
	return mw.PrincipalFromContext(ctx)
}

func isNodeRole(role mw.Role) bool {
	norm := mw.Role(strings.ToLower(strings.TrimSpace(string(role))))
	return norm == mw.RoleExecutionNode || norm == mw.RoleRemoteNode
}

func checkContentLengthHeader(c *app.RequestContext, maxBytes int64, hostID string) error {
	rawLen := strings.TrimSpace(string(c.Request.Header.Peek("Content-Length")))
	if rawLen == "" {
		return nil
	}
	declared, err := strconv.ParseInt(rawLen, 10, 64)
	if err != nil || declared < 0 {
		return errno.InvalidRequest.WithMessage("Invalid Content-Length header.")
	}
	if declared > maxBytes {
		return errno.PayloadTooLarge.
			WithMessage("Host artifact exceeds maximum allowed size.").
			WithDetails(map[string]string{
				"max_bytes":      strconv.FormatInt(maxBytes, 10),
				"content_length": strconv.FormatInt(declared, 10),
				"host_id":        hostID,
			})
	}
	return nil
}

func requestBodyReader(c *app.RequestContext) io.Reader {
	if c.Request.IsBodyStream() {
		if stream := c.Request.BodyStream(); stream != nil {
			return stream
		}
	}
	return bytes.NewReader(c.Request.Body())
}
