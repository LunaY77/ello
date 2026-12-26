package node

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// DefaultNodeConfigFilename is the filename used for stateless node credentials.
const DefaultNodeConfigFilename = "node.json"

var hostIDSlugPattern = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// DefaultNodeCapabilities returns the platform-appropriate default capability
// set advertised by a freshly joined execution node on the current OS.
func DefaultNodeCapabilities() []protocol.Capability {
	return DefaultNodeCapabilitiesForOS(runtime.GOOS)
}

// DefaultNodeCapabilitiesForOS derives the default capability set for goos:
// linux nodes advertise linux_shell in addition to local_git and local_fs,
// whereas non-Linux nodes only advertise cross-platform local_git and local_fs.
func DefaultNodeCapabilitiesForOS(goos string) []protocol.Capability {
	if goos == "linux" {
		return []protocol.Capability{
			protocol.CapabilityLinuxShell,
			protocol.CapabilityLocalGit,
			protocol.CapabilityLocalFS,
		}
	}
	return []protocol.Capability{
		protocol.CapabilityLocalGit,
		protocol.CapabilityLocalFS,
	}
}

// Config holds stateless pairing credentials and local capabilities stored
// in node.json (zero database state).
type Config struct {
	Version           int                    `json:"version"`
	Endpoint          string                 `json:"endpoint"`
	DeviceID          string                 `json:"device_id"`
	DeviceToken       string                 `json:"device_token"`
	HostID            string                 `json:"host_id"`
	DisplayName       string                 `json:"display_name"`
	ServerID          string                 `json:"server_id"`
	ServerName        string                 `json:"server_name,omitempty"`
	ServerPublicKey   string                 `json:"server_public_key"`
	ServerFingerprint string                 `json:"server_fingerprint"`
	Capabilities      []protocol.Capability  `json:"capabilities"`
	Transport         protocol.TransportKind `json:"transport"`
}

// ConfigSummary is a redacted view of Config safe for CLI output.
type ConfigSummary struct {
	Configured         bool                   `json:"configured"`
	ConfigPath         string                 `json:"config_path,omitempty"`
	Version            int                    `json:"version,omitempty"`
	Endpoint           string                 `json:"endpoint,omitempty"`
	HostID             string                 `json:"host_id,omitempty"`
	DisplayName        string                 `json:"display_name,omitempty"`
	DeviceID           string                 `json:"device_id,omitempty"`
	DeviceTokenPreview string                 `json:"device_token_preview,omitempty"`
	ServerID           string                 `json:"server_id,omitempty"`
	ServerName         string                 `json:"server_name,omitempty"`
	ServerFingerprint  string                 `json:"server_fingerprint,omitempty"`
	Capabilities       []protocol.Capability  `json:"capabilities,omitempty"`
	Transport          protocol.TransportKind `json:"transport,omitempty"`
}

// RedactedSummary returns a credential-scrubbed summary without plaintext token material.
func (c Config) RedactedSummary(configPath string) ConfigSummary {
	preview := c.DeviceToken
	if idx := strings.IndexByte(preview, '.'); idx >= 0 {
		preview = preview[:idx]
	} else if len(preview) > 12 {
		preview = preview[:12]
	}
	return ConfigSummary{
		Configured:         true,
		ConfigPath:         configPath,
		Version:            c.Version,
		Endpoint:           c.Endpoint,
		HostID:             c.HostID,
		DisplayName:        c.DisplayName,
		DeviceID:           c.DeviceID,
		DeviceTokenPreview: preview + "...[REDACTED]",
		ServerID:           c.ServerID,
		ServerName:         c.ServerName,
		ServerFingerprint:  c.ServerFingerprint,
		Capabilities:       append([]protocol.Capability(nil), c.Capabilities...),
		Transport:          c.Transport,
	}
}

// Validate checks required Config fields and capability values.
func (c Config) Validate() error {
	if c.Version < 1 {
		return errors.New("node config version must be >= 1")
	}
	if strings.TrimSpace(c.Endpoint) == "" || strings.TrimSpace(c.DeviceID) == "" || strings.TrimSpace(c.DeviceToken) == "" {
		return errors.New("node config requires endpoint, device_id, and device_token")
	}
	if _, err := protocol.ValidateSafeHostID(c.HostID); err != nil {
		return err
	}
	if strings.TrimSpace(c.DisplayName) == "" || len(c.DisplayName) > 128 {
		return errors.New("node config display_name must be 1..128 characters")
	}
	if strings.TrimSpace(c.ServerID) == "" || strings.TrimSpace(c.ServerPublicKey) == "" || strings.TrimSpace(c.ServerFingerprint) == "" {
		return errors.New("node config requires server_id, server_public_key, and server_fingerprint")
	}
	if len(c.Capabilities) == 0 {
		return errors.New("node config requires at least one capability")
	}
	for _, capName := range c.Capabilities {
		if !protocol.IsValidCapability(capName) {
			return fmt.Errorf("unsupported capability %q in node config", capName)
		}
	}
	if c.Transport != "" && c.Transport != protocol.TransportDirect && c.Transport != protocol.TransportRelay {
		return fmt.Errorf("unsupported transport %q in node config", c.Transport)
	}
	return nil
}

// DetectNodePlatform returns the pairing protocol platform identifier for the current OS.
func DetectNodePlatform() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

// DetectNodeOSArch returns the current node's (os, arch) metadata identifiers.
func DetectNodeOSArch() (string, string) {
	return runtime.GOOS, runtime.GOARCH
}

// GenerateDefaultHostID creates a cross-platform safe host_id derived from hostname.
func GenerateDefaultHostID(hostname string) (string, error) {
	raw := strings.TrimSpace(hostname)
	if raw == "" {
		if h, err := os.Hostname(); err == nil {
			raw = h
		}
	}
	if raw == "" {
		raw = "node"
	}
	slug := strings.Trim(hostIDSlugPattern.ReplaceAllString(strings.ToLower(raw), "-"), ".-_")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	if slug == "" {
		slug = "node"
	}
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate host_id suffix: %w", err)
	}
	return protocol.ValidateSafeHostID(fmt.Sprintf("node-%s-%s", slug, hex.EncodeToString(buf)))
}

// ResolveDefaultNodeConfigPath resolves $ELLO_HOME/node.json safely without
// invoking filepath.EvalSymlinks before verifying the path chain.
func ResolveDefaultNodeConfigPath() (string, error) {
	baseHome := strings.TrimSpace(os.Getenv("ELLO_HOME"))
	if baseHome == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home directory: %w", err)
		}
		baseHome = filepath.Join(userHome, ".ello")
	}
	if err := protocol.ValidatePathSyntax(baseHome); err != nil {
		return "", err
	}
	absHome, err := filepath.Abs(baseHome)
	if err != nil {
		return "", fmt.Errorf("resolve ELLO_HOME path: %w", err)
	}
	cleanHome := filepath.Clean(absHome)
	if err := protocol.AssertNoReparseChain(cleanHome, ""); err != nil {
		return "", err
	}
	return filepath.Join(cleanHome, DefaultNodeConfigFilename), nil
}

// SaveNodeConfig validates cfg and writes it atomically to path with owner-only
// permissions and symlink/NTFS junction protection on target and parent chain.
func SaveNodeConfig(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal node config: %w", err)
	}
	raw = append(raw, '\n')
	return WriteSecretFileAtomic(path, raw)
}

// LoadNodeConfig verifies that path and its ancestor chain contain no symlinks
// or NTFS junctions, ensures path is a regular file, and decodes Config.
func LoadNodeConfig(path string) (Config, error) {
	raw, err := ReadSecretFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := protocol.DecodeStrictObject(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse node config: %w", err)
	}
	if cfg.Transport == "" {
		cfg.Transport = protocol.TransportDirect
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// ReadSecretFile validates syntax and reparse-point safety on path and every
// ancestor without calling filepath.EvalSymlinks, confirms regular-file status,
// and reads the file through os.OpenRoot.
func ReadSecretFile(path string) ([]byte, error) {
	if err := protocol.ValidatePathSyntax(path); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve secret file path: %w", err)
	}
	cleanPath := filepath.Clean(absPath)
	if err := protocol.AssertNoReparseChain(cleanPath, ""); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errno.WorkspaceInvalidPath.WithMessage("Secret file path is not a regular file.")
	}
	parent := filepath.Dir(cleanPath)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, fmt.Errorf("open secret parent directory: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()
	return root.ReadFile(filepath.Base(cleanPath))
}

// WriteSecretFileAtomic atomically persists data to path with owner-only
// permissions (POSIX 0600 or Windows SE_DACL_PROTECTED owner DACL) backed by
// server/pkg/safefs while blocking active and dangling symlinks or NTFS junctions
// across the entire target and parent directory chain.
func WriteSecretFileAtomic(path string, data []byte) error {
	if err := protocol.ValidatePathSyntax(path); err != nil {
		return err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve secret file path: %w", err)
	}
	cleanPath := filepath.Clean(absPath)
	if err := protocol.AssertNoReparseChain(cleanPath, ""); err != nil {
		return err
	}
	if fi, statErr := os.Lstat(cleanPath); statErr == nil {
		if !fi.Mode().IsRegular() {
			return errno.WorkspaceInvalidPath.WithMessage("Secret destination is not a regular file.")
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("lstat secret destination: %w", statErr)
	}
	return safefs.ReplaceFileAtomic(cleanPath, data, 0o600, true)
}
