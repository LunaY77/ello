package hostbridge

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

	"github.com/LunaY77/ello/server/pkg/errno"
)

// DefaultNodeConfigFilename is the filename used for stateless node credentials.
const DefaultNodeConfigFilename = "node.json"

var hostIDSlugPattern = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// DefaultNodeCapabilities returns the default capability set advertised by a
// freshly joined execution node.
func DefaultNodeCapabilities() []Capability {
	return []Capability{
		CapabilityLinuxShell,
		CapabilityLocalGit,
		CapabilityLocalFS,
	}
}

// NodeConfig holds stateless pairing credentials and local capabilities stored
// in node.json (zero database state).
type NodeConfig struct {
	Version           int           `json:"version"`
	Endpoint          string        `json:"endpoint"`
	DeviceID          string        `json:"device_id"`
	DeviceToken       string        `json:"device_token"`
	HostID            string        `json:"host_id"`
	DisplayName       string        `json:"display_name"`
	ServerID          string        `json:"server_id"`
	ServerName        string        `json:"server_name,omitempty"`
	ServerPublicKey   string        `json:"server_public_key"`
	ServerFingerprint string        `json:"server_fingerprint"`
	Capabilities      []Capability  `json:"capabilities"`
	Transport         TransportKind `json:"transport"`
}

// NodeConfigSummary is a redacted view of NodeConfig safe for CLI output.
type NodeConfigSummary struct {
	Configured         bool          `json:"configured"`
	ConfigPath         string        `json:"config_path,omitempty"`
	Version            int           `json:"version,omitempty"`
	Endpoint           string        `json:"endpoint,omitempty"`
	HostID             string        `json:"host_id,omitempty"`
	DisplayName        string        `json:"display_name,omitempty"`
	DeviceID           string        `json:"device_id,omitempty"`
	DeviceTokenPreview string        `json:"device_token_preview,omitempty"`
	ServerID           string        `json:"server_id,omitempty"`
	ServerName         string        `json:"server_name,omitempty"`
	ServerFingerprint  string        `json:"server_fingerprint,omitempty"`
	Capabilities       []Capability  `json:"capabilities,omitempty"`
	Transport          TransportKind `json:"transport,omitempty"`
}

// RedactedSummary returns a credential-scrubbed summary without plaintext token material.
func (c NodeConfig) RedactedSummary(configPath string) NodeConfigSummary {
	preview := c.DeviceToken
	if idx := strings.IndexByte(preview, '.'); idx >= 0 {
		preview = preview[:idx]
	} else if len(preview) > 12 {
		preview = preview[:12]
	}
	return NodeConfigSummary{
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
		Capabilities:       append([]Capability(nil), c.Capabilities...),
		Transport:          c.Transport,
	}
}

// Validate checks required NodeConfig fields and capability values.
func (c NodeConfig) Validate() error {
	if c.Version < 1 {
		return errors.New("node config version must be >= 1")
	}
	if strings.TrimSpace(c.Endpoint) == "" || strings.TrimSpace(c.DeviceID) == "" || strings.TrimSpace(c.DeviceToken) == "" {
		return errors.New("node config requires endpoint, device_id, and device_token")
	}
	if _, err := ValidateSafeHostID(c.HostID); err != nil {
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
		if !IsValidCapability(capName) {
			return fmt.Errorf("unsupported capability %q in node config", capName)
		}
	}
	if c.Transport != "" && c.Transport != TransportDirect && c.Transport != TransportRelay {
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
	return ValidateSafeHostID(fmt.Sprintf("node-%s-%s", slug, hex.EncodeToString(buf)))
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
	if err := ValidatePathSyntax(baseHome); err != nil {
		return "", err
	}
	absHome, err := filepath.Abs(baseHome)
	if err != nil {
		return "", fmt.Errorf("resolve ELLO_HOME path: %w", err)
	}
	cleanHome := filepath.Clean(absHome)
	if err := AssertNoReparseChain(cleanHome, ""); err != nil {
		return "", err
	}
	return filepath.Join(cleanHome, DefaultNodeConfigFilename), nil
}

// SaveNodeConfig validates cfg and writes it atomically to path with owner-only
// permissions and symlink/NTFS junction protection on target and parent chain.
func SaveNodeConfig(path string, cfg NodeConfig) error {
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
// or NTFS junctions, ensures path is a regular file, and decodes NodeConfig.
func LoadNodeConfig(path string) (NodeConfig, error) {
	raw, err := ReadSecretFile(path)
	if err != nil {
		return NodeConfig{}, err
	}
	var cfg NodeConfig
	if err := decodeStrictObject(raw, &cfg); err != nil {
		return NodeConfig{}, fmt.Errorf("parse node config: %w", err)
	}
	if cfg.Transport == "" {
		cfg.Transport = TransportDirect
	}
	if err := cfg.Validate(); err != nil {
		return NodeConfig{}, err
	}
	return cfg, nil
}

// ReadSecretFile validates syntax and reparse-point safety on path and every
// ancestor without calling filepath.EvalSymlinks, confirms regular-file status,
// and reads the file through os.OpenRoot.
func ReadSecretFile(path string) ([]byte, error) {
	if err := ValidatePathSyntax(path); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve secret file path: %w", err)
	}
	cleanPath := filepath.Clean(absPath)
	if err := AssertNoReparseChain(cleanPath, ""); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errno.InvalidPathKind.WithMessage("Secret file path is not a regular file.")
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
// permissions (POSIX 0600 or Windows SE_DACL_PROTECTED owner DACL) while
// blocking active and dangling symlinks or NTFS junctions across the entire
// target and parent directory chain.
func WriteSecretFileAtomic(path string, data []byte) error {
	if err := ValidatePathSyntax(path); err != nil {
		return err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve secret file path: %w", err)
	}
	cleanPath := filepath.Clean(absPath)
	parent := filepath.Dir(cleanPath)
	if err := AssertNoReparseChain(cleanPath, ""); err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create secret parent directory: %w", err)
	}
	if err := AssertNoReparseChain(cleanPath, ""); err != nil {
		return err
	}
	if fi, statErr := os.Lstat(cleanPath); statErr == nil {
		if !fi.Mode().IsRegular() {
			return errno.InvalidPathKind.WithMessage("Secret destination is not a regular file.")
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("lstat secret destination: %w", statErr)
	}

	tmpPath, err := writeTempSecretFile(parent, filepath.Base(cleanPath), data)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := AssertNoReparseChain(cleanPath, ""); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmpPath, cleanPath); err != nil {
		return fmt.Errorf("publish secret file: %w", err)
	}
	cleanup = false
	return restrictSecretFilePermissions(cleanPath)
}

func writeTempSecretFile(parent, baseName string, data []byte) (string, error) {
	tmpFile, err := os.CreateTemp(parent, "."+baseName+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp secret file: %w", err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		if !success {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		return "", fmt.Errorf("write temp secret file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return "", fmt.Errorf("sync temp secret file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("close temp secret file: %w", err)
	}
	if err := restrictSecretFilePermissions(tmpPath); err != nil {
		return "", err
	}
	success = true
	return tmpPath, nil
}
