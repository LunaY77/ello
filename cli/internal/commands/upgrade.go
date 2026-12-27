package commands

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

const (
	defaultUpgradeRepo        = "LunaY77/ello"
	defaultGitHubAPIBase      = "https://api.github.com"
	checksumAssetName         = "SHA256SUMS.txt"
	maxGitHubJSONBytes        = 4 * 1024 * 1024
	maxChecksumFileBytes      = 1 * 1024 * 1024
	maxUpgradeArchiveBytes    = 256 * 1024 * 1024
	maxExtractedBinaryBytes   = 256 * 1024 * 1024
	maxTotalDecompressedBytes = 512 * 1024 * 1024
	maxArchiveEntries         = 256
	upgradeHTTPTimeout        = 120 * time.Second
	localServerProbeTimeout   = 800 * time.Millisecond
)

var (
	githubRepoPattern     = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	versionTagSafeRe      = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,128}$`)
	sha256Hex64Pattern    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	binaryArchiveNameRe   = regexp.MustCompile(`^ello-binaries_(.+)_(darwin|linux|windows)_(amd64|arm64)\.(tar\.gz|zip)$`)
	uniqueOldBackupSuffix = regexp.MustCompile(`^\.\d+\.\d+(?:\.\d+)?\.old$`)
)

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName     string               `json:"tag_name"`
	Name        string               `json:"name"`
	HTMLURL     string               `json:"html_url"`
	Draft       bool                 `json:"draft"`
	Prerelease  bool                 `json:"prerelease"`
	PublishedAt string               `json:"published_at"`
	Assets      []githubReleaseAsset `json:"assets"`
}

// upgradeCheckResponse is the deterministic AX JSON payload emitted by `ello upgrade --check`.
type upgradeCheckResponse struct {
	OK              bool   `json:"ok"`
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	UpdateAvailable bool   `json:"update_available"`
	Prerelease      bool   `json:"prerelease"`
	TagName         string `json:"tag_name"`
	ReleaseURL      string `json:"release_url"`
	AssetName       string `json:"asset_name"`
	DownloadURL     string `json:"download_url"`
}

// upgradeApplyResponse is the deterministic AX JSON payload emitted by `ello upgrade`.
type upgradeApplyResponse struct {
	OK              bool     `json:"ok"`
	Upgraded        bool     `json:"upgraded"`
	CurrentVersion  string   `json:"current_version"`
	LatestVersion   string   `json:"latest_version"`
	UpdateAvailable bool     `json:"update_available"`
	Prerelease      bool     `json:"prerelease"`
	TagName         string   `json:"tag_name"`
	ReleaseURL      string   `json:"release_url"`
	AssetName       string   `json:"asset_name"`
	DownloadURL     string   `json:"download_url"`
	SHA256          string   `json:"sha256"`
	UpdatedBinaries []string `json:"updated_binaries"`
}

type upgradeOptions struct {
	checkOnly  bool
	prerelease bool
	version    string
	all        bool
	repo       string

	// Injectable hooks for deterministic cross-platform unit tests.
	goos           string
	goarch         string
	apiBase        string
	executablePath string
	httpClient     *http.Client
	isServerActive func(ctx context.Context, cmd *cobra.Command, rt *clictx.Runtime) (bool, string)
	renameFile     func(oldPath, newPath string) error
	probeLocked    func(targetPath string) error
}

func newUpgradeCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello upgrade [--check] [--pre] [--version vX.Y.Z] [--all] [--repo LunaY77/ello]"
	opts := &upgradeOptions{
		repo: defaultUpgradeRepo,
	}

	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Check for updates or self-upgrade ello (and optionally ello-server) from verified releases",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello upgrade")
			}
			return runUpgrade(cmd.Context(), cmd, rt, *opts, hint)
		}),
	}

	f := cmd.Flags()
	f.BoolVar(&opts.checkOnly, "check", false, "Query release metadata and emit update status JSON without modifying binaries")
	f.BoolVar(&opts.prerelease, "pre", false, "Include pre-release and nightly builds when resolving the latest version")
	f.StringVar(&opts.version, "version", "", "Target a specific release version or tag (e.g. v0.2.0)")
	f.BoolVar(&opts.all, "all", false, "Also upgrade the sibling ello-server binary in the same directory when stopped")
	f.StringVar(&opts.repo, "repo", defaultUpgradeRepo, "GitHub owner/repository hosting release artifacts")
	return cmd
}

func runUpgrade(ctx context.Context, cmd *cobra.Command, rt *clictx.Runtime, opts upgradeOptions, hint string) error {
	goos := opts.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.goarch
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	repo := strings.TrimSpace(opts.repo)
	if !githubRepoPattern.MatchString(repo) || strings.Contains(repo, "..") {
		return clictx.InvalidRequestErr(
			fmt.Sprintf("Invalid --repo %q: expected 'owner/name'.", opts.repo),
			hint,
			map[string]any{"repo": opts.repo},
		)
	}

	requestedVersion := strings.TrimSpace(opts.version)
	if requestedVersion != "" && (!versionTagSafeRe.MatchString(requestedVersion) || strings.Contains(requestedVersion, "..")) {
		return clictx.InvalidRequestErr(
			fmt.Sprintf("Invalid --version %q.", opts.version),
			hint,
			map[string]any{"version": opts.version},
		)
	}

	apiBase := strings.TrimSpace(opts.apiBase)
	if apiBase == "" {
		apiBase = strings.TrimSpace(os.Getenv("ELLO_UPGRADE_API_BASE"))
	}
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}
	parsedBase, err := validateUpgradeHTTPSURL(apiBase, "ELLO_UPGRADE_API_BASE", true)
	if err != nil {
		return err
	}
	allowLoopbackHTTP := strings.EqualFold(parsedBase.Scheme, "http")
	cleanBase := strings.TrimRight(parsedBase.String(), "/")

	if !opts.checkOnly && rt.IsDryRun() {
		planPath := fmt.Sprintf("/repos/%s/releases/latest", repo)
		var q url.Values
		if requestedVersion != "" {
			tag := requestedVersion
			if tag != "nightly" && !strings.HasPrefix(tag, "v") {
				tag = "v" + tag
			}
			planPath = fmt.Sprintf("/repos/%s/releases/tags/%s", repo, tag)
		} else if opts.prerelease {
			planPath = fmt.Sprintf("/repos/%s/releases", repo)
			q = url.Values{"per_page": []string{"30"}}
		}
		return rt.EmitDryRun(cmd, http.MethodGet, planPath, q, nil, map[string]any{
			"repo":       repo,
			"prerelease": opts.prerelease,
			"version":    requestedVersion,
			"all":        opts.all,
			"os":         goos,
			"arch":       goarch,
		})
	}

	client := opts.httpClient
	if client == nil {
		client = newUpgradeHTTPClient(parsedBase.Scheme, parsedBase.Host, allowLoopbackHTTP)
	}
	authToken := resolveGitHubToken()

	rel, latestVer, asset, err := resolveTargetRelease(ctx, client, cleanBase, parsedBase.Scheme, parsedBase.Host, authToken, repo, requestedVersion, opts.prerelease, goos, goarch, hint)
	if err != nil {
		return err
	}

	currentVer := normalizeVersionNumber(rt.Version())
	if currentVer == "" {
		currentVer = rt.Version()
	}

	var updateAvailable bool
	if requestedVersion != "" {
		updateAvailable = compareReleaseVersions(currentVer, latestVer) != 0
	} else {
		updateAvailable = compareReleaseVersions(currentVer, latestVer) < 0
	}

	releaseURL := strings.TrimSpace(rel.HTMLURL)
	if releaseURL == "" {
		releaseURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, rel.TagName)
	}

	var assetName, downloadURL string
	if asset != nil {
		assetName = asset.Name
		downloadURL = asset.BrowserDownloadURL
	}

	if opts.checkOnly {
		if asset == nil {
			return clictx.NotFoundErr(
				output.CodeNotFound,
				fmt.Sprintf("Release %s does not publish a binary archive for %s/%s.", rel.TagName, goos, goarch),
				hint,
				map[string]any{"tag_name": rel.TagName, "os": goos, "arch": goarch},
			)
		}
		if _, err := validateUpgradeHTTPSURL(downloadURL, "asset download_url", allowLoopbackHTTP); err != nil {
			return err
		}
		return rt.WriteResult(cmd, upgradeCheckResponse{
			OK:              true,
			CurrentVersion:  currentVer,
			LatestVersion:   latestVer,
			UpdateAvailable: updateAvailable,
			Prerelease:      rel.Prerelease,
			TagName:         rel.TagName,
			ReleaseURL:      releaseURL,
			AssetName:       assetName,
			DownloadURL:     downloadURL,
		})
	}

	if asset == nil {
		return clictx.NotFoundErr(
			output.CodeNotFound,
			fmt.Sprintf("Release %s does not publish a binary archive for %s/%s.", rel.TagName, goos, goarch),
			hint,
			map[string]any{"tag_name": rel.TagName, "os": goos, "arch": goarch},
		)
	}

	if !updateAvailable && requestedVersion == "" {
		return rt.WriteResult(cmd, upgradeApplyResponse{
			OK:              true,
			Upgraded:        false,
			CurrentVersion:  currentVer,
			LatestVersion:   latestVer,
			UpdateAvailable: false,
			Prerelease:      rel.Prerelease,
			TagName:         rel.TagName,
			ReleaseURL:      releaseURL,
			AssetName:       assetName,
			DownloadURL:     downloadURL,
			SHA256:          "",
			UpdatedBinaries: []string{},
		})
	}

	checksumAsset := findReleaseAssetByName(rel.Assets, checksumAssetName)
	if checksumAsset == nil {
		return clictx.NotFoundErr(
			output.CodeNotFound,
			fmt.Sprintf("Release %s is missing required %s manifest; refusing unverified binary upgrade.", rel.TagName, checksumAssetName),
			hint,
			map[string]any{"tag_name": rel.TagName, "missing_asset": checksumAssetName},
		)
	}

	if _, err := validateUpgradeHTTPSURL(checksumAsset.BrowserDownloadURL, "SHA256SUMS.txt download_url", allowLoopbackHTTP); err != nil {
		return err
	}
	if _, err := validateUpgradeHTTPSURL(downloadURL, "archive download_url", allowLoopbackHTTP); err != nil {
		return err
	}

	cliPath, err := resolveTargetCLIExecutable(opts.executablePath)
	if err != nil {
		return err
	}
	if err := rejectBundledDesktopAppTarget(cliPath); err != nil {
		return err
	}
	cleanupStaleOldBackups(cliPath)

	var serverPath string
	if opts.all {
		serverPath = filepath.Join(filepath.Dir(cliPath), binaryFilename("ello-server", goos))
		if err := clictx.ValidateLocalFilePath(serverPath); err != nil {
			return clictx.ValidationErr(err.Error())
		}
		if err := rejectBundledDesktopAppTarget(serverPath); err != nil {
			return err
		}
		cleanupStaleOldBackups(serverPath)

		probeActive := opts.isServerActive
		if probeActive == nil {
			probeActive = detectActiveLocalServer
		}
		if active, activeDetail := probeActive(ctx, cmd, rt); active {
			return clictx.ConflictErr(
				output.CodeResourceBusy,
				fmt.Sprintf("Local ello-server is currently running (%s); refusing to overwrite active daemon.", activeDetail),
				"Stop ello-server first (or quit Ello Desktop so its managed daemon exits), then re-run 'ello upgrade --all'. To update only the CLI now, run 'ello upgrade' without '--all'.",
				map[string]any{
					"reason":      "server_running",
					"server_path": serverPath,
					"detail":      activeDetail,
				},
			)
		}
	}

	checksumRaw, err := downloadAssetBytes(ctx, client, parsedBase.Scheme, parsedBase.Host, authToken, checksumAsset.BrowserDownloadURL, maxChecksumFileBytes, hint)
	if err != nil {
		return err
	}
	expectedSHA, ok := lookupExpectedSHA256(string(checksumRaw), assetName)
	if !ok {
		return clictx.RuntimeErr(
			output.CodeInternalError,
			fmt.Sprintf("%s in release %s does not contain an entry for %s.", checksumAssetName, rel.TagName, assetName),
			hint,
			map[string]any{"reason": "checksum_entry_missing", "asset_name": assetName, "tag_name": rel.TagName},
		)
	}

	archiveBytes, err := downloadAssetBytes(ctx, client, parsedBase.Scheme, parsedBase.Host, authToken, downloadURL, maxUpgradeArchiveBytes, hint)
	if err != nil {
		return err
	}
	actualSum := sha256.Sum256(archiveBytes)
	actualSHA := hex.EncodeToString(actualSum[:])
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return clictx.RuntimeErr(
			output.CodeInternalError,
			fmt.Sprintf("SHA-256 verification failed for %s: expected %s, got %s.", assetName, expectedSHA, actualSHA),
			"Aborting upgrade because the downloaded archive did not match SHA256SUMS.txt. Retry later or inspect the GitHub Release assets.",
			map[string]any{
				"reason":          "checksum_mismatch",
				"asset_name":      assetName,
				"expected_sha256": expectedSHA,
				"actual_sha256":   actualSHA,
			},
		)
	}

	wantBins := map[string]bool{
		binaryFilename("ello", goos): true,
	}
	if opts.all {
		wantBins[binaryFilename("ello-server", goos)] = true
	}

	extracted, err := extractVerifiedBinaries(archiveBytes, assetName, wantBins)
	if err != nil {
		return err
	}

	targets := make([]executableUpgradeTarget, 0, 2)
	if opts.all {
		srvName := binaryFilename("ello-server", goos)
		targets = append(targets, executableUpgradeTarget{
			Path:     serverPath,
			NewBytes: extracted[srvName],
			IsServer: true,
		})
	}
	cliName := binaryFilename("ello", goos)
	targets = append(targets, executableUpgradeTarget{
		Path:     cliPath,
		NewBytes: extracted[cliName],
		IsServer: false,
	})

	if err := applyExecutableUpgrades(targets, goos, opts.renameFile, opts.probeLocked); err != nil {
		return err
	}

	updatedPaths := make([]string, 0, len(targets))
	for _, tgt := range targets {
		updatedPaths = append(updatedPaths, tgt.Path)
	}

	return rt.WriteResult(cmd, upgradeApplyResponse{
		OK:              true,
		Upgraded:        true,
		CurrentVersion:  currentVer,
		LatestVersion:   latestVer,
		UpdateAvailable: updateAvailable,
		Prerelease:      rel.Prerelease,
		TagName:         rel.TagName,
		ReleaseURL:      releaseURL,
		AssetName:       assetName,
		DownloadURL:     downloadURL,
		SHA256:          actualSHA,
		UpdatedBinaries: updatedPaths,
	})
}

func newUpgradeHTTPClient(trustedAPIScheme, trustedAPIHost string, allowLoopbackHTTP bool) *http.Client {
	return &http.Client{
		Timeout: upgradeHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if _, err := validateUpgradeHTTPSURL(req.URL.String(), "redirect target", allowLoopbackHTTP); err != nil {
				return err
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("refusing HTTPS to HTTP downgrade during redirect")
			}
			if !strings.EqualFold(req.URL.Scheme, trustedAPIScheme) || !strings.EqualFold(req.URL.Host, trustedAPIHost) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

// validateUpgradeHTTPSURL enforces HTTPS for all GitHub API and asset URLs,
// permitting cleartext loopback HTTP strictly when allowLoopbackHTTP is true
// (i.e. when ELLO_UPGRADE_API_BASE itself is configured to a local loopback
// test server). HTTPS API sessions never allow downgrade to loopback HTTP.
func validateUpgradeHTTPSURL(rawURL, field string, allowLoopbackHTTP bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, clictx.ValidationCodeErr(output.CodeInvalidRequest, fmt.Sprintf("%s must not be empty.", field), "", nil)
	}
	if err := clictx.ValidateNoControlChars(trimmed, field); err != nil {
		return nil, clictx.ValidationCodeErr(output.CodeInvalidRequest, err.Error(), "", nil)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil, clictx.ValidationCodeErr(output.CodeInvalidRequest, fmt.Sprintf("Invalid %s URL %q.", field, rawURL), "", nil)
	}
	if parsed.User != nil {
		return nil, clictx.ValidationCodeErr(output.CodeInvalidRequest, fmt.Sprintf("%s must not embed URL userinfo credentials.", field), "", nil)
	}
	if parsed.Fragment != "" {
		return nil, clictx.ValidationCodeErr(output.CodeInvalidRequest, fmt.Sprintf("%s must not contain a URL fragment.", field), "", nil)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
		return parsed, nil
	case "http":
		if allowLoopbackHTTP && isLoopbackUpgradeHost(parsed.Hostname()) {
			return parsed, nil
		}
		return nil, clictx.ValidationCodeErr(
			output.CodeInvalidRequest,
			fmt.Sprintf("Refusing insecure HTTP %s %q: HTTPS is required.", field, rawURL),
			"Use an https:// release endpoint.",
			map[string]any{"reason": "https_required", "field": field},
		)
	default:
		return nil, clictx.ValidationCodeErr(
			output.CodeInvalidRequest,
			fmt.Sprintf("Unsupported URL scheme %q in %s.", parsed.Scheme, field),
			"",
			map[string]any{"reason": "unsupported_scheme", "scheme": parsed.Scheme},
		)
	}
}

func isLoopbackUpgradeHost(hostname string) bool {
	h := strings.TrimSpace(strings.ToLower(hostname))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func resolveGitHubToken() string {
	for _, key := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

func resolveTargetRelease(
	ctx context.Context,
	client *http.Client,
	apiBase, trustedAPIScheme, trustedAPIHost, authToken, repo, requestedVersion string,
	includePre bool,
	goos, goarch, hint string,
) (*githubRelease, string, *githubReleaseAsset, error) {
	if requestedVersion != "" {
		candidates := tagCandidates(requestedVersion)
		var lastErr error
		for i, tag := range candidates {
			endpoint := fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBase, repo, url.PathEscape(tag))
			var rel githubRelease
			status, err := fetchGitHubJSON(ctx, client, trustedAPIScheme, trustedAPIHost, authToken, endpoint, &rel, hint)
			if err == nil {
				ver, asset := matchPlatformReleaseAsset(&rel, goos, goarch)
				return &rel, ver, asset, nil
			}
			lastErr = err
			if status != http.StatusNotFound || i == len(candidates)-1 {
				return nil, "", nil, lastErr
			}
		}
		return nil, "", nil, lastErr
	}

	if !includePre {
		endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
		var rel githubRelease
		if _, err := fetchGitHubJSON(ctx, client, trustedAPIScheme, trustedAPIHost, authToken, endpoint, &rel, hint); err != nil {
			return nil, "", nil, err
		}
		ver, asset := matchPlatformReleaseAsset(&rel, goos, goarch)
		return &rel, ver, asset, nil
	}

	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=30", apiBase, repo)
	var releases []githubRelease
	if _, err := fetchGitHubJSON(ctx, client, trustedAPIScheme, trustedAPIHost, authToken, endpoint, &releases, hint); err != nil {
		return nil, "", nil, err
	}

	hasNightly := false
	for i := range releases {
		if strings.EqualFold(strings.TrimSpace(releases[i].TagName), "nightly") {
			hasNightly = true
			break
		}
	}
	if !hasNightly {
		nightlyEndpoint := fmt.Sprintf("%s/repos/%s/releases/tags/nightly", apiBase, repo)
		var nightlyRel githubRelease
		if _, err := fetchGitHubJSON(ctx, client, trustedAPIScheme, trustedAPIHost, authToken, nightlyEndpoint, &nightlyRel, hint); err == nil && !nightlyRel.Draft {
			releases = append(releases, nightlyRel)
		}
	}

	var bestRel *githubRelease
	var bestVer string
	var bestAsset *githubReleaseAsset
	for i := range releases {
		rel := &releases[i]
		if rel.Draft {
			continue
		}
		ver, asset := matchPlatformReleaseAsset(rel, goos, goarch)
		if bestRel == nil {
			bestRel = rel
			bestVer = ver
			bestAsset = asset
			continue
		}
		// Prefer releases that actually carry an asset for this os/arch when comparing ties,
		// otherwise pick the highest semantic version across published releases.
		cmp := compareReleaseVersions(bestVer, ver)
		if cmp < 0 || (cmp == 0 && bestAsset == nil && asset != nil) {
			bestRel = rel
			bestVer = ver
			bestAsset = asset
		}
	}
	if bestRel == nil {
		return nil, "", nil, clictx.NotFoundErr(
			output.CodeNotFound,
			fmt.Sprintf("No published releases found for %s.", repo),
			hint,
			map[string]any{"repo": repo},
		)
	}
	return bestRel, bestVer, bestAsset, nil
}

func tagCandidates(raw string) []string {
	v := strings.TrimSpace(raw)
	if v == "nightly" {
		return []string{"nightly"}
	}
	if strings.HasPrefix(v, "v") {
		return []string{v, strings.TrimPrefix(v, "v")}
	}
	return []string{"v" + v, v}
}

func matchPlatformReleaseAsset(rel *githubRelease, goos, goarch string) (string, *githubReleaseAsset) {
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	tagVer := normalizeVersionNumber(rel.TagName)

	// 1. Exact match if tag carries a clean SemVer number.
	if tagVer != "" && tagVer != "nightly" {
		exactName := fmt.Sprintf("ello-binaries_%s_%s_%s.%s", tagVer, goos, goarch, ext)
		if a := findReleaseAssetByName(rel.Assets, exactName); a != nil {
			return tagVer, a
		}
	}

	// 2. Pattern match `ello-binaries_<ver>_<goos>_<goarch>.<ext>` (supports rolling `nightly` tags).
	suffix := fmt.Sprintf("_%s_%s.%s", goos, goarch, ext)
	for i := range rel.Assets {
		a := &rel.Assets[i]
		if strings.HasPrefix(a.Name, "ello-binaries_") && strings.HasSuffix(a.Name, suffix) {
			extractedVer := strings.TrimSuffix(strings.TrimPrefix(a.Name, "ello-binaries_"), suffix)
			if extractedVer != "" {
				return normalizeVersionNumber(extractedVer), a
			}
		}
	}

	// 3. Fallback: derive version from any architecture's `ello-binaries_<ver>_*` asset or tag name.
	for _, a := range rel.Assets {
		if m := binaryArchiveNameRe.FindStringSubmatch(a.Name); len(m) == 5 {
			return normalizeVersionNumber(m[1]), nil
		}
	}
	if tagVer != "" {
		return tagVer, nil
	}
	return strings.TrimSpace(rel.TagName), nil
}

func findReleaseAssetByName(assets []githubReleaseAsset, want string) *githubReleaseAsset {
	for i := range assets {
		if assets[i].Name == want {
			return &assets[i]
		}
	}
	return nil
}

func fetchGitHubJSON(
	ctx context.Context,
	client *http.Client,
	trustedAPIScheme, trustedAPIHost, authToken, endpoint string,
	dst any,
	hint string,
) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, clictx.ValidationCodeErr(output.CodeInvalidRequest, err.Error(), hint, nil)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ello-cli-upgrade")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if authToken != "" && strings.EqualFold(req.URL.Scheme, trustedAPIScheme) && strings.EqualFold(req.URL.Host, trustedAPIHost) {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, clictx.RetryableErr(
			output.CodeUpstreamError,
			fmt.Sprintf("Failed to query release metadata from %s: %v", req.URL.Host, err),
			hint,
			map[string]any{"reason": "github_api_unreachable"},
		)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGitHubJSONBytes+1))
	if readErr != nil {
		return resp.StatusCode, clictx.RetryableErr(output.CodeUpstreamError, readErr.Error(), hint, nil)
	}
	if int64(len(raw)) > maxGitHubJSONBytes {
		return resp.StatusCode, clictx.RuntimeErr(output.CodeInternalError, "GitHub release metadata exceeded 4 MiB limit.", hint, nil)
	}

	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, mapGitHubHTTPError(resp.StatusCode, endpoint, raw, hint)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return resp.StatusCode, clictx.RuntimeErr(
			output.CodeInternalError,
			fmt.Sprintf("Invalid JSON in GitHub release metadata: %v", err),
			hint,
			nil,
		)
	}
	return resp.StatusCode, nil
}

func downloadAssetBytes(
	ctx context.Context,
	client *http.Client,
	trustedAPIScheme, trustedAPIHost, authToken, assetURL string,
	maxBytes int64,
	hint string,
) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return nil, clictx.ValidationCodeErr(output.CodeInvalidRequest, err.Error(), hint, nil)
	}
	req.Header.Set("User-Agent", "ello-cli-upgrade")
	if authToken != "" && strings.EqualFold(req.URL.Scheme, trustedAPIScheme) && strings.EqualFold(req.URL.Host, trustedAPIHost) {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, clictx.RetryableErr(
			output.CodeUpstreamError,
			fmt.Sprintf("Failed to download release asset %s: %v", assetURL, err),
			hint,
			map[string]any{"reason": "download_failed"},
		)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, mapGitHubHTTPError(resp.StatusCode, assetURL, errBody, hint)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, clictx.RetryableErr(output.CodeUpstreamError, fmt.Sprintf("Interrupted while downloading asset: %v", err), hint, nil)
	}
	if int64(len(data)) > maxBytes {
		return nil, clictx.RuntimeErr(
			output.CodeUpstreamError,
			fmt.Sprintf("Downloaded asset exceeded %d byte safety ceiling.", maxBytes),
			hint,
			map[string]any{"max_bytes": maxBytes},
		)
	}
	return data, nil
}

func mapGitHubHTTPError(status int, endpoint string, body []byte, hint string) error {
	var msgPayload struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &msgPayload)
	detail := strings.TrimSpace(msgPayload.Message)
	if detail == "" {
		detail = fmt.Sprintf("GitHub endpoint returned HTTP %d", status)
	}

	switch status {
	case http.StatusNotFound:
		return clictx.NotFoundErr(
			output.CodeNotFound,
			fmt.Sprintf("Release or asset not found (%s).", detail),
			hint,
			map[string]any{"status": status, "endpoint": endpoint},
		)
	case http.StatusUnauthorized:
		return clictx.AuthErr(
			output.CodeAuthUnauthenticated,
			fmt.Sprintf("GitHub authentication failed: %s", detail),
			"Verify or unset GITHUB_TOKEN / GH_TOKEN and retry.",
			map[string]any{"status": status},
		)
	case http.StatusForbidden, http.StatusTooManyRequests:
		if strings.Contains(strings.ToLower(detail), "rate limit") || status == http.StatusTooManyRequests {
			return clictx.RetryableErr(
				output.CodeUpstreamRateLimited,
				fmt.Sprintf("GitHub API rate limit exceeded: %s", detail),
				"Set GITHUB_TOKEN to raise the GitHub API rate limit, or retry later.",
				map[string]any{"status": status},
			)
		}
		return clictx.AuthErr(
			output.CodeAuthForbidden,
			fmt.Sprintf("GitHub access denied: %s", detail),
			"Check GITHUB_TOKEN repository permissions.",
			map[string]any{"status": status},
		)
	default:
		if status >= 500 {
			return clictx.RetryableErr(
				output.CodeUpstreamError,
				fmt.Sprintf("GitHub upstream error (HTTP %d): %s", status, detail),
				hint,
				map[string]any{"status": status},
			)
		}
		return clictx.RuntimeErr(
			output.CodeInternalError,
			fmt.Sprintf("Unexpected GitHub response (HTTP %d): %s", status, detail),
			hint,
			map[string]any{"status": status},
		)
	}
}

// lookupExpectedSHA256 parses GNU/BSD sha256sum lines (`<64-hex>  <name>` or
// `<64-hex> *<name>`) and returns the lowercase hex digest for targetAsset.
func lookupExpectedSHA256(manifest, targetAsset string) (string, bool) {
	for _, rawLine := range strings.Split(manifest, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := fields[0]
		if !sha256Hex64Pattern.MatchString(digest) {
			continue
		}
		namePart := strings.TrimSpace(strings.TrimPrefix(line, digest))
		namePart = strings.TrimPrefix(namePart, "*")
		namePart = strings.TrimSpace(namePart)
		namePart = strings.TrimPrefix(namePart, "./")
		if namePart == targetAsset || path.Base(strings.ReplaceAll(namePart, `\`, "/")) == targetAsset {
			return strings.ToLower(digest), true
		}
	}
	return "", false
}

// extractVerifiedBinaries extracts only the expected top-level binary filenames
// (`ello`/`ello.exe` and optional `ello-server`/`ello-server.exe`) from a
// `.tar.gz` or `.zip` archive in memory while strictly blocking path traversal
// (`..`, absolute paths, drive letters) and symbolic/hard links.
func extractVerifiedBinaries(archiveBytes []byte, assetName string, wantBins map[string]bool) (map[string][]byte, error) {
	var (
		found map[string][]byte
		err   error
	)
	switch {
	case strings.HasSuffix(assetName, ".tar.gz") || strings.HasSuffix(assetName, ".tgz"):
		found, err = extractTarGzBinaries(archiveBytes, wantBins)
	case strings.HasSuffix(assetName, ".zip"):
		found, err = extractZipBinaries(archiveBytes, wantBins)
	default:
		return nil, clictx.ValidationCodeErr(
			output.CodeInvalidRequest,
			fmt.Sprintf("Unsupported archive format %q.", assetName),
			"",
			map[string]any{"asset_name": assetName},
		)
	}
	if err != nil {
		return nil, err
	}
	for name := range wantBins {
		if len(found[name]) == 0 {
			return nil, clictx.RuntimeErr(
				output.CodeInternalError,
				fmt.Sprintf("Verified archive %s did not contain expected binary %q.", assetName, name),
				"",
				map[string]any{"reason": "missing_binary_in_archive", "binary": name, "asset_name": assetName},
			)
		}
	}
	return found, nil
}

func validateArchiveEntryPath(rawName string) (string, error) {
	if rawName == "" || strings.ContainsRune(rawName, '\x00') {
		return "", errors.New("archive entry contains empty or NUL filename")
	}
	norm := strings.ReplaceAll(rawName, `\`, "/")
	if strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
		return "", fmt.Errorf("unsafe absolute or drive-qualified archive entry %q", rawName)
	}
	trimmed := strings.TrimPrefix(norm, "./")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("zip-slip path traversal archive entry %q", rawName)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/") {
		// Reject nested directory entries for binary extraction; release archives are flat top-level files.
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return "", fmt.Errorf("zip-slip path traversal archive entry %q", rawName)
		}
		return "", nil
	}
	return cleaned, nil
}

type boundedStreamReader struct {
	r        io.Reader
	limit    int64
	read     int64
	exceeded bool
}

var errDecompressedLimitExceeded = errors.New("archive decompressed stream exceeded safety ceiling")

func (b *boundedStreamReader) Read(p []byte) (int, error) {
	if b.exceeded {
		return 0, errDecompressedLimitExceeded
	}
	remaining := b.limit - b.read
	if remaining <= 0 {
		// Probe one byte to distinguish exact-limit EOF from overflow.
		var probe [1]byte
		n, err := b.r.Read(probe[:])
		if n > 0 {
			b.exceeded = true
			return 0, errDecompressedLimitExceeded
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := b.r.Read(p)
	b.read += int64(n)
	return n, err
}

func validateArchiveDirPath(rawName string) error {
	if rawName == "" || strings.ContainsRune(rawName, '\x00') {
		return errors.New("archive directory entry contains empty or NUL filename")
	}
	norm := strings.ReplaceAll(rawName, `\`, "/")
	if norm == "." || norm == "./" {
		return nil
	}
	if strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
		return fmt.Errorf("unsafe absolute or drive-qualified archive directory entry %q", rawName)
	}
	trimmed := strings.TrimSuffix(norm, "/")
	_, err := validateArchiveEntryPath(trimmed)
	return err
}

func extractTarGzBinaries(archiveBytes []byte, wantBins map[string]bool) (map[string][]byte, error) {
	return extractTarGzBinariesWithLimits(archiveBytes, wantBins, maxTotalDecompressedBytes, maxArchiveEntries)
}

func extractTarGzBinariesWithLimits(archiveBytes []byte, wantBins map[string]bool, maxTotalBytes int64, maxEntries int) (map[string][]byte, error) {
	gzr, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		return nil, clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Open tar.gz stream: %v", err), "", map[string]any{"reason": "corrupt_archive"})
	}
	defer func() { _ = gzr.Close() }()

	bounded := &boundedStreamReader{r: gzr, limit: maxTotalBytes}
	tr := tar.NewReader(bounded)
	out := make(map[string][]byte, len(wantBins))
	entryCount := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, errDecompressedLimitExceeded) || bounded.exceeded {
			return nil, clictx.RuntimeErr(
				output.CodeUpstreamError,
				fmt.Sprintf("Tar.gz archive exceeded %d byte total decompressed safety ceiling.", maxTotalBytes),
				"",
				map[string]any{"reason": "archive_decompression_limit"},
			)
		}
		if err != nil {
			return nil, clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Read tar entry: %v", err), "", map[string]any{"reason": "corrupt_archive"})
		}
		entryCount++
		if entryCount > maxEntries {
			return nil, clictx.RuntimeErr(
				output.CodeUpstreamError,
				fmt.Sprintf("Tar.gz archive exceeded maximum allowed entry count (%d).", maxEntries),
				"",
				map[string]any{"reason": "archive_entry_limit"},
			)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}
		if hdr.Typeflag == tar.TypeDir {
			if pErr := validateArchiveDirPath(hdr.Name); pErr != nil {
				return nil, clictx.RuntimeErr(output.CodeInternalError, pErr.Error(), "", map[string]any{"reason": "unsafe_archive_entry", "entry": hdr.Name})
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, clictx.RuntimeErr(
				output.CodeInternalError,
				fmt.Sprintf("Refusing archive containing non-regular entry %q (type=%d).", hdr.Name, hdr.Typeflag),
				"",
				map[string]any{"reason": "unsafe_archive_entry", "entry": hdr.Name},
			)
		}
		baseName, pErr := validateArchiveEntryPath(hdr.Name)
		if pErr != nil {
			return nil, clictx.RuntimeErr(output.CodeInternalError, pErr.Error(), "", map[string]any{"reason": "unsafe_archive_entry", "entry": hdr.Name})
		}
		if hdr.Size < 0 || hdr.Size > maxExtractedBinaryBytes {
			return nil, clictx.RuntimeErr(
				output.CodeUpstreamError,
				fmt.Sprintf("Archive entry %q declares unsafe size %d.", hdr.Name, hdr.Size),
				"",
				map[string]any{"reason": "archive_decompression_limit"},
			)
		}
		if !wantBins[baseName] {
			continue
		}
		data, rErr := io.ReadAll(io.LimitReader(tr, maxExtractedBinaryBytes+1))
		if errors.Is(rErr, errDecompressedLimitExceeded) || bounded.exceeded {
			return nil, clictx.RuntimeErr(
				output.CodeUpstreamError,
				fmt.Sprintf("Tar.gz archive exceeded %d byte total decompressed safety ceiling.", maxTotalBytes),
				"",
				map[string]any{"reason": "archive_decompression_limit"},
			)
		}
		if rErr != nil {
			return nil, clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Read binary %s from tar: %v", baseName, rErr), "", nil)
		}
		if int64(len(data)) > maxExtractedBinaryBytes {
			return nil, clictx.RuntimeErr(output.CodeUpstreamError, fmt.Sprintf("Extracted binary %s exceeds safety limit.", baseName), "", nil)
		}
		out[baseName] = data
	}
	return out, nil
}

func extractZipBinaries(archiveBytes []byte, wantBins map[string]bool) (map[string][]byte, error) {
	return extractZipBinariesWithLimits(archiveBytes, wantBins, maxTotalDecompressedBytes, maxArchiveEntries)
}

func extractZipBinariesWithLimits(archiveBytes []byte, wantBins map[string]bool, maxTotalBytes int64, maxEntries int) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil {
		return nil, clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Open zip archive: %v", err), "", map[string]any{"reason": "corrupt_archive"})
	}
	if len(zr.File) > maxEntries {
		return nil, clictx.RuntimeErr(
			output.CodeUpstreamError,
			fmt.Sprintf("Zip archive exceeded maximum allowed entry count (%d).", maxEntries),
			"",
			map[string]any{"reason": "archive_entry_limit"},
		)
	}
	out := make(map[string][]byte, len(wantBins))
	var totalDecompressed int64
	for _, zf := range zr.File {
		mode := zf.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil, clictx.RuntimeErr(
				output.CodeInternalError,
				fmt.Sprintf("Refusing zip archive containing symlink entry %q.", zf.Name),
				"",
				map[string]any{"reason": "unsafe_archive_entry", "entry": zf.Name},
			)
		}
		if zf.FileInfo().IsDir() {
			if pErr := validateArchiveDirPath(zf.Name); pErr != nil {
				return nil, clictx.RuntimeErr(output.CodeInternalError, pErr.Error(), "", map[string]any{"reason": "unsafe_archive_entry", "entry": zf.Name})
			}
			continue
		}
		if !mode.IsRegular() {
			return nil, clictx.RuntimeErr(
				output.CodeInternalError,
				fmt.Sprintf("Refusing zip archive containing special file %q.", zf.Name),
				"",
				map[string]any{"reason": "unsafe_archive_entry", "entry": zf.Name},
			)
		}
		baseName, pErr := validateArchiveEntryPath(zf.Name)
		if pErr != nil {
			return nil, clictx.RuntimeErr(output.CodeInternalError, pErr.Error(), "", map[string]any{"reason": "unsafe_archive_entry", "entry": zf.Name})
		}
		if !wantBins[baseName] {
			continue
		}
		if zf.UncompressedSize64 > uint64(maxExtractedBinaryBytes) {
			return nil, clictx.RuntimeErr(
				output.CodeUpstreamError,
				fmt.Sprintf("Zip entry %s exceeds safety limit.", baseName),
				"",
				map[string]any{"reason": "archive_decompression_limit"},
			)
		}
		rc, oErr := zf.Open()
		if oErr != nil {
			return nil, clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Open zip entry %s: %v", baseName, oErr), "", nil)
		}
		remaining := maxTotalBytes - totalDecompressed
		if remaining < 0 {
			remaining = 0
		}
		readCap := int64(maxExtractedBinaryBytes)
		if remaining < readCap {
			readCap = remaining
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, readCap+1))
		_ = rc.Close()
		if rErr != nil {
			return nil, clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Read zip entry %s: %v", baseName, rErr), "", nil)
		}
		if int64(len(data)) > readCap {
			return nil, clictx.RuntimeErr(
				output.CodeUpstreamError,
				fmt.Sprintf("Zip archive exceeded %d byte decompressed safety ceiling.", maxTotalBytes),
				"",
				map[string]any{"reason": "archive_decompression_limit"},
			)
		}
		totalDecompressed += int64(len(data))
		out[baseName] = data
	}
	return out, nil
}

func resolveTargetCLIExecutable(override string) (string, error) {
	exePath := strings.TrimSpace(override)
	if exePath == "" {
		resolved, err := os.Executable()
		if err != nil {
			return "", clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Locate current ello executable: %v", err), "", nil)
		}
		// Resolve symlinks for standard user-bin symlinks (e.g. /usr/local/bin/ello -> Cellar)
		// before validating the real binary target path.
		if realExe, rErr := filepath.EvalSymlinks(resolved); rErr == nil {
			exePath = realExe
		} else {
			exePath = resolved
		}
	} else if realExe, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		exePath = realExe
	}
	if err := clictx.ValidateLocalFilePath(exePath); err != nil {
		return "", clictx.ValidationErr(err.Error())
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return "", clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Resolve executable path: %v", err), "", nil)
	}
	if err := clictx.AssertSafeParentDirs(filepath.Dir(absExe)); err != nil {
		return "", clictx.ValidationErr(err.Error())
	}
	return absExe, nil
}

// isBundledDesktopAppPath reports whether targetPath (or its symlink-resolved
// real path) resides inside a macOS .app bundle or packaged desktop resources
// directory where in-place binary replacement would break code signing.
func isBundledDesktopAppPath(targetPath string) bool {
	candidates := []string{targetPath}
	if realFile, err := filepath.EvalSymlinks(targetPath); err == nil && realFile != "" {
		candidates = append(candidates, realFile)
	}
	if realParent, err := filepath.EvalSymlinks(filepath.Dir(targetPath)); err == nil && realParent != "" {
		candidates = append(candidates, filepath.Join(realParent, filepath.Base(targetPath)))
	}
	for _, cand := range candidates {
		norm := strings.ToLower(filepath.ToSlash(cand))
		if strings.Contains(norm, ".app/contents/") ||
			strings.Contains(norm, "/resources/bin/darwin-") ||
			strings.Contains(norm, "/resources/bin/win32-") ||
			strings.Contains(norm, "/resources/bin/linux-") {
			return true
		}
	}
	return false
}

func rejectBundledDesktopAppTarget(targetPath string) error {
	if !isBundledDesktopAppPath(targetPath) {
		return nil
	}
	return clictx.AuthErr(
		output.CodePolicyBlocked,
		fmt.Sprintf("Refusing in-place upgrade of bundled desktop app binary %s: modifying files inside an app bundle invalidates its code signature.", targetPath),
		"Update Ello Desktop via the latest release installer, or install standalone CLI binaries into ~/.local/bin using scripts/install.sh (or %LOCALAPPDATA%\\Ello\\bin via scripts/install.ps1).",
		map[string]any{
			"reason":      "bundled_desktop_app_binary",
			"binary_path": targetPath,
		},
	)
}

func detectActiveLocalServer(ctx context.Context, cmd *cobra.Command, rt *clictx.Runtime) (bool, string) {
	disc := rt.InspectLiveServerDiscovery()
	if disc.Found && disc.Alive {
		return true, fmt.Sprintf("pid=%d url=%s", disc.PID, disc.URL)
	}

	candidates := make([]string, 0, 3)
	seen := make(map[string]bool, 3)
	addCandidate := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		candidates = append(candidates, trimmed)
	}

	addCandidate(rt.ControlPlaneURL(cmd))
	addCandidate(disc.URL)
	addCandidate(clictx.DefaultControlPlaneURL)

	for _, candidate := range candidates {
		if !transport.IsLocalEndpoint(candidate) {
			continue
		}
		if probeLocalHealthz(ctx, candidate) {
			return true, fmt.Sprintf("url=%s /healthz=200", candidate)
		}
	}
	return false, ""
}

func probeLocalHealthz(ctx context.Context, endpoint string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, localServerProbeTimeout)
	defer cancel()

	noRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	var (
		probeClient *http.Client
		probeURL    string
	)
	if strings.HasPrefix(strings.ToLower(endpoint), "unix://") {
		sockPath := strings.TrimSpace(endpoint[len("unix://"):])
		if sockPath == "" {
			return false
		}
		tr := &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dCtx, "unix", sockPath)
			},
		}
		defer tr.CloseIdleConnections()
		probeClient = &http.Client{
			Transport:     tr,
			Timeout:       localServerProbeTimeout,
			CheckRedirect: noRedirect,
		}
		probeURL = "http://unix/healthz"
	} else {
		probeClient = &http.Client{
			Timeout:       localServerProbeTimeout,
			CheckRedirect: noRedirect,
		}
		probeURL = strings.TrimRight(endpoint, "/") + "/healthz"
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return false
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

type executableUpgradeTarget struct {
	Path     string
	NewBytes []byte
	IsServer bool
}

type stagedExecutableTarget struct {
	absTarget    string
	tmpPath      string
	backupPath   string
	targetExists bool
	isServer     bool
}

// applyExecutableUpgrades installs one or two binaries (ello + optional
// ello-server) transactionally:
//  1. Validates every path, runs the Windows exclusive-lock probe for running
//     server executables, and stages all replacement bytes into synced sibling
//     temp files (`0755`) before modifying any live binary.
//  2. Rotates each existing target to a safe unique backup path and moves the
//     staged file into place.
//  3. Keeps every backup until ALL targets succeed; if any target fails during
//     commit, rolls back every previously committed target in reverse order so
//     `ello` and `ello-server` never drift across mismatched versions.
func applyExecutableUpgrades(
	targets []executableUpgradeTarget,
	goos string,
	renameFn func(oldPath, newPath string) error,
	probeLockedFn func(targetPath string) error,
) error {
	if renameFn == nil {
		renameFn = os.Rename
	}
	if probeLockedFn == nil {
		probeLockedFn = probeExecutableNotLocked
	}

	staged := make([]*stagedExecutableTarget, 0, len(targets))
	cleanupStagedTemps := func() {
		for _, s := range staged {
			if s.tmpPath != "" {
				_ = os.Remove(s.tmpPath)
				s.tmpPath = ""
			}
		}
	}
	defer cleanupStagedTemps()

	// Step 1: validate, lock-probe, and stage all replacement binaries to synced temp files.
	for _, tgt := range targets {
		if err := clictx.ValidateLocalFilePath(tgt.Path); err != nil {
			return clictx.ValidationErr(err.Error())
		}
		absTarget, err := filepath.Abs(tgt.Path)
		if err != nil {
			return clictx.RuntimeErr(output.CodeInternalError, err.Error(), "", nil)
		}
		parent := filepath.Dir(absTarget)
		if err := clictx.AssertSafeParentDirs(parent); err != nil {
			return clictx.ValidationErr(err.Error())
		}
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Prepare target directory %s: %v", parent, err), "", nil)
		}

		targetExists := false
		if fi, statErr := os.Lstat(absTarget); statErr == nil {
			if err := clictx.AssertNotReparseOrSymlink(absTarget, fi); err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if fi.IsDir() {
				return clictx.ValidationErr(fmt.Sprintf("Target executable path is a directory: %s", absTarget))
			}
			targetExists = true
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return clictx.RuntimeErr(output.CodeInternalError, statErr.Error(), "", nil)
		}

		if targetExists && goos == "windows" && tgt.IsServer {
			if lockErr := probeLockedFn(absTarget); lockErr != nil {
				return clictx.ConflictErr(
					output.CodeResourceBusy,
					fmt.Sprintf("Cannot replace %s because it is locked by a running process: %v", absTarget, lockErr),
					"Stop ello-server (or quit Ello Desktop) before running 'ello upgrade --all'.",
					map[string]any{"reason": "file_in_use", "server_path": absTarget},
				)
			}
		}

		tmpFile, err := os.CreateTemp(parent, ".ello-upgrade-*")
		if err != nil {
			return clictx.AuthErr(
				output.CodeWorkspacePathForbidden,
				fmt.Sprintf("Cannot write temporary binary in %s: %v", parent, err),
				fmt.Sprintf("Verify write permissions on %s (avoid sudo if installed in ~/.local/bin).", parent),
				map[string]any{"dir": parent},
			)
		}
		tmpPath := tmpFile.Name()
		entry := &stagedExecutableTarget{
			absTarget:    absTarget,
			tmpPath:      tmpPath,
			targetExists: targetExists,
			isServer:     tgt.IsServer,
		}
		staged = append(staged, entry)

		if _, err := tmpFile.Write(tgt.NewBytes); err != nil {
			_ = tmpFile.Close()
			return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Write upgraded binary: %v", err), "", nil)
		}
		if err := tmpFile.Sync(); err != nil {
			_ = tmpFile.Close()
			return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Sync upgraded binary: %v", err), "", nil)
		}
		if err := tmpFile.Close(); err != nil {
			return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Close upgraded binary: %v", err), "", nil)
		}
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Chmod upgraded binary: %v", err), "", nil)
		}
	}

	// Step 2: rotate originals to safe backup paths and switch every staged binary into place.
	committed := make([]*stagedExecutableTarget, 0, len(staged))
	rollbackCommitted := func() {
		for i := len(committed) - 1; i >= 0; i-- {
			c := committed[i]
			if c.targetExists && c.backupPath != "" {
				_ = os.Remove(c.absTarget)
				_ = os.Rename(c.backupPath, c.absTarget)
			} else if !c.targetExists {
				_ = os.Remove(c.absTarget)
			}
		}
	}

	for _, s := range staged {
		cleanupStaleOldBackups(s.absTarget)
		if s.targetExists {
			backupPath, bErr := allocateUniqueBackupPath(s.absTarget)
			if bErr != nil {
				rollbackCommitted()
				return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Allocate backup path for %s: %v", s.absTarget, bErr), "", nil)
			}
			if err := renameFn(s.absTarget, backupPath); err != nil {
				rollbackCommitted()
				if goos == "windows" && s.isServer {
					return clictx.ConflictErr(
						output.CodeResourceBusy,
						fmt.Sprintf("Cannot replace %s because it is locked by a running process: %v", s.absTarget, err),
						"Stop ello-server (or quit Ello Desktop) before running 'ello upgrade --all'.",
						map[string]any{"reason": "file_in_use", "server_path": s.absTarget},
					)
				}
				return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Backup existing executable %s: %v", s.absTarget, err), "", nil)
			}
			s.backupPath = backupPath
		}

		if err := renameFn(s.tmpPath, s.absTarget); err != nil {
			// Restore current target first if it was rotated out, then roll back prior targets.
			if s.targetExists && s.backupPath != "" {
				_ = os.Rename(s.backupPath, s.absTarget)
			}
			rollbackCommitted()
			return clictx.RuntimeErr(output.CodeInternalError, fmt.Sprintf("Install upgraded executable %s: %v", s.absTarget, err), "", nil)
		}
		s.tmpPath = ""
		committed = append(committed, s)
	}

	// Step 3: remove backups only after ALL targets succeeded.
	// On Windows the active CLI image cannot be unlinked while running, so its
	// backup is left for cleanupCurrentExecutableOldBackup() on next startup.
	for _, c := range committed {
		if c.backupPath == "" {
			continue
		}
		if goos == "windows" && !c.isServer {
			continue
		}
		_ = os.Remove(c.backupPath)
	}
	return nil
}

// allocateUniqueBackupPath prefers `<absTarget>.old` when unoccupied, and falls
// back to a unique `<absTarget>.<pid>.<unixnano>.old` sibling when `.old` is
// blocked by an active process, antivirus scanner, or non-regular entry.
func allocateUniqueBackupPath(absTarget string) (string, error) {
	primary := absTarget + ".old"
	if _, err := os.Lstat(primary); errors.Is(err, os.ErrNotExist) {
		return primary, nil
	}
	pid := os.Getpid()
	nowNano := time.Now().UnixNano()
	for attempt := range 64 {
		var cand string
		if attempt == 0 {
			cand = fmt.Sprintf("%s.%d.%d.old", absTarget, pid, nowNano)
		} else {
			cand = fmt.Sprintf("%s.%d.%d.%d.old", absTarget, pid, nowNano, attempt)
		}
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("could not find unused backup filename next to %s", absTarget)
}

func binaryFilename(stem, goos string) string {
	if goos == "windows" {
		return stem + ".exe"
	}
	return stem
}

// cleanupCurrentExecutableOldBackup silently removes leftover `<ello.exe>.old`
// and `<ello.exe>.<pid>.<ts>.old` sibling files created by prior self-upgrades
// on Windows, resolving symlinks and verifying directory safety first.
func cleanupCurrentExecutableOldBackup() {
	if runtime.GOOS != "windows" {
		return
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return
	}
	realExe, err := filepath.EvalSymlinks(exe)
	if err != nil || strings.TrimSpace(realExe) == "" {
		return
	}
	cleanupStaleOldBackups(realExe)
}

func isMatchingOldBackupName(targetBase, entryName string) bool {
	if entryName == targetBase+".old" {
		return true
	}
	if !strings.HasPrefix(entryName, targetBase) {
		return false
	}
	suffix := entryName[len(targetBase):]
	return uniqueOldBackupSuffix.MatchString(suffix)
}

func cleanupStaleOldBackups(targetPath string) {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" || clictx.ValidateLocalFilePath(trimmed) != nil {
		return
	}
	absTarget, err := filepath.Abs(trimmed)
	if err != nil {
		return
	}
	parent := filepath.Dir(absTarget)
	if clictx.AssertSafeParentDirs(parent) != nil {
		return
	}
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		realParent = parent
	}
	targetBase := filepath.Base(absTarget)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !isMatchingOldBackupName(targetBase, name) {
			continue
		}
		candPath := filepath.Join(parent, name)
		fi, lErr := os.Lstat(candPath)
		if lErr != nil {
			continue
		}
		if clictx.AssertNotReparseOrSymlink(candPath, fi) != nil || !fi.Mode().IsRegular() {
			continue
		}
		if realCand, rErr := filepath.EvalSymlinks(candPath); rErr != nil || filepath.Dir(realCand) != realParent {
			continue
		}
		_ = os.Remove(candPath)
	}
}

type parsedSemver struct {
	major int
	minor int
	patch int
	pre   string
}

func normalizeVersionNumber(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

func parseSemver(raw string) (parsedSemver, bool) {
	clean := normalizeVersionNumber(raw)
	if clean == "" {
		return parsedSemver{}, false
	}
	if plusIdx := strings.IndexByte(clean, '+'); plusIdx >= 0 {
		clean = clean[:plusIdx]
	}
	var pre string
	if dashIdx := strings.IndexByte(clean, '-'); dashIdx >= 0 {
		pre = clean[dashIdx+1:]
		clean = clean[:dashIdx]
		if pre == "" {
			return parsedSemver{}, false
		}
	}
	parts := strings.Split(clean, ".")
	if len(parts) != 3 {
		return parsedSemver{}, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	minV, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || minV < 0 || pat < 0 {
		return parsedSemver{}, false
	}
	return parsedSemver{major: maj, minor: minV, patch: pat, pre: pre}, true
}

// compareReleaseVersions compares two SemVer 2.0.0 version strings:
// returns -1 when a < b, 0 when a == b, and +1 when a > b.
// Non-SemVer development placeholders (e.g. "dev") sort below valid releases.
func compareReleaseVersions(a, b string) int {
	sa, okA := parseSemver(a)
	sb, okB := parseSemver(b)
	if !okA && !okB {
		return strings.Compare(normalizeVersionNumber(a), normalizeVersionNumber(b))
	}
	if !okA {
		return -1
	}
	if !okB {
		return 1
	}
	if sa.major != sb.major {
		if sa.major < sb.major {
			return -1
		}
		return 1
	}
	if sa.minor != sb.minor {
		if sa.minor < sb.minor {
			return -1
		}
		return 1
	}
	if sa.patch != sb.patch {
		if sa.patch < sb.patch {
			return -1
		}
		return 1
	}
	if sa.pre == sb.pre {
		return 0
	}
	// Normal release outranks pre-release of the same major.minor.patch.
	if sa.pre == "" {
		return 1
	}
	if sb.pre == "" {
		return -1
	}
	aParts := strings.Split(sa.pre, ".")
	bParts := strings.Split(sb.pre, ".")
	limit := len(aParts)
	if len(bParts) < limit {
		limit = len(bParts)
	}
	for i := range limit {
		if aParts[i] == bParts[i] {
			continue
		}
		ai, aNumErr := strconv.Atoi(aParts[i])
		bi, bNumErr := strconv.Atoi(bParts[i])
		switch {
		case aNumErr == nil && bNumErr == nil:
			if ai < bi {
				return -1
			}
			return 1
		case aNumErr == nil && bNumErr != nil:
			return -1
		case aNumErr != nil && bNumErr == nil:
			return 1
		default:
			return strings.Compare(aParts[i], bParts[i])
		}
	}
	if len(aParts) < len(bParts) {
		return -1
	}
	if len(aParts) > len(bParts) {
		return 1
	}
	return 0
}
