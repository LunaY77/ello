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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

func buildTestTarGz(t *testing.T, entries []struct {
	name     string
	typeflag byte
	linkname string
	body     []byte
},
) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for _, entry := range entries {
		tf := entry.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     entry.name,
			Mode:     0o755,
			Size:     int64(len(entry.body)),
			Typeflag: tf,
			Linkname: entry.linkname,
		}
		if tf == tar.TypeSymlink || tf == tar.TypeDir {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar WriteHeader(%s): %v", entry.name, err)
		}
		if len(entry.body) > 0 && tf == tar.TypeReg {
			if _, err := tw.Write(entry.body); err != nil {
				t.Fatalf("tar Write(%s): %v", entry.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, entries []struct {
	name    string
	mode    os.FileMode
	content []byte
},
) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		hdr := &zip.FileHeader{
			Name:   entry.name,
			Method: zip.Deflate,
		}
		if entry.mode != 0 {
			hdr.SetMode(entry.mode)
		} else {
			hdr.SetMode(0o755)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip CreateHeader(%s): %v", entry.name, err)
		}
		if _, err := w.Write(entry.content); err != nil {
			t.Fatalf("zip Write(%s): %v", entry.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return buf.Bytes()
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestVersionFlagsAndMetadataJSON(t *testing.T) {
	origVersion, origCommit, origBuildTime := Version, Commit, BuildTime
	Version = "0.2.0-test"
	Commit = "deadbeef"
	BuildTime = "2026-12-27T01:02:03Z"
	t.Cleanup(func() {
		Version = origVersion
		Commit = origCommit
		BuildTime = origBuildTime
	})

	for _, arg := range []string{"--version", "-v"} {
		var outBuf, errBuf bytes.Buffer
		if err := Execute([]string{arg}, nil, &outBuf, &errBuf); err != nil {
			t.Fatalf("ello %s failed: %v (stderr=%s)", arg, err, errBuf.String())
		}
		got := outBuf.String()
		if !strings.Contains(got, "0.2.0-test") || !strings.Contains(got, "deadbeef") || !strings.Contains(got, "2026-12-27T01:02:03Z") {
			t.Fatalf("unexpected %s output: %q", arg, got)
		}
	}

	var outBuf, errBuf bytes.Buffer
	if err := Execute([]string{"version", "--json"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("ello version --json failed: %v (stderr=%s)", err, errBuf.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal version --json: %v (raw=%s)", err, outBuf.String())
	}
	if payload["ok"] != true ||
		payload["binary"] != "ello" ||
		payload["version"] != "0.2.0-test" ||
		payload["commit"] != "deadbeef" ||
		payload["build_time"] != "2026-12-27T01:02:03Z" ||
		payload["os"] != runtime.GOOS ||
		payload["arch"] != runtime.GOARCH {
		t.Fatalf("unexpected ello version --json payload: %+v", payload)
	}
}

func TestCompareReleaseVersionsSemver(t *testing.T) {
	cases := []struct {
		a    string
		b    string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v0.1.0", "0.1.0", 0},
		{"0.1.0", "0.2.0", -1},
		{"0.2.0", "0.1.9", 1},
		{"0.2.0-alpha.1", "0.2.0", -1},
		{"0.2.0", "0.2.0-rc.1", 1},
		{"0.2.0-alpha.1", "0.2.0-alpha.2", -1},
		{"0.2.0-rc.2", "0.2.0-rc.10", -1},
		{"0.2.0-alpha.1", "0.2.0-beta.1", -1},
		{"0.1.0", "0.1.1-nightly.20261227.42", -1},
		{"0.1.1-nightly.20261227.42", "0.1.1-nightly.20261227.43", -1},
		{"0.1.1-nightly.20261227.9", "0.1.1-nightly.20261227.10", -1},
		{"0.1.1-nightly.20261227.42", "0.1.1-nightly.20261227.42", 0},
		{"0.2.0-nightly.20261226", "0.2.0-nightly.20261227", -1},
		{"0.2.0+build1", "0.2.0+build2", 0},
		{"dev", "0.1.0", -1},
	}
	for _, tc := range cases {
		if got := compareReleaseVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareReleaseVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestUpgradeCheckAndPrereleaseSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))
	t.Setenv("GITHUB_TOKEN", "ghp_mock_rate_limit_token")

	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	stableAsset := fmt.Sprintf("ello-binaries_0.2.0_%s_%s.%s", runtime.GOOS, runtime.GOARCH, ext)
	nightlyAsset := fmt.Sprintf("ello-binaries_0.3.0-nightly.20261227_%s_%s.%s", runtime.GOOS, runtime.GOARCH, ext)

	var sawBearerHeader string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawBearerHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:    "v0.2.0",
				HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/v0.2.0",
				Prerelease: false,
				Assets: []githubReleaseAsset{
					{Name: stableAsset, BrowserDownloadURL: srv.URL + "/assets/" + stableAsset},
					{Name: checksumAssetName, BrowserDownloadURL: srv.URL + "/assets/SHA256SUMS.txt"},
				},
			})
		case "/repos/LunaY77/ello/releases":
			_ = json.NewEncoder(w).Encode([]githubRelease{
				{
					TagName:    "v0.4.0-draft",
					Draft:      true,
					Prerelease: true,
				},
				{
					TagName:    "v0.2.0",
					HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/v0.2.0",
					Prerelease: false,
					Assets: []githubReleaseAsset{
						{Name: stableAsset, BrowserDownloadURL: srv.URL + "/assets/" + stableAsset},
					},
				},
				{
					TagName:    "nightly",
					HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/nightly",
					Prerelease: true,
					Assets: []githubReleaseAsset{
						{Name: nightlyAsset, BrowserDownloadURL: srv.URL + "/assets/" + nightlyAsset},
						{Name: checksumAssetName, BrowserDownloadURL: srv.URL + "/assets/SHA256SUMS.txt"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ELLO_UPGRADE_API_BASE", srv.URL)

	// 1. Stable `--check`
	var outBuf, errBuf bytes.Buffer
	if err := Execute([]string{"upgrade", "--check"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("upgrade --check failed: %v (stderr=%s)", err, errBuf.String())
	}
	if sawBearerHeader != "Bearer ghp_mock_rate_limit_token" {
		t.Fatalf("expected GITHUB_TOKEN bearer header on GitHub API call, got %q", sawBearerHeader)
	}
	var checkResp upgradeCheckResponse
	if err := json.Unmarshal(outBuf.Bytes(), &checkResp); err != nil {
		t.Fatalf("decode check JSON: %v (raw=%s)", err, outBuf.String())
	}
	if !checkResp.OK ||
		!checkResp.UpdateAvailable ||
		checkResp.Prerelease ||
		checkResp.LatestVersion != "0.2.0" ||
		checkResp.TagName != "v0.2.0" ||
		checkResp.AssetName != stableAsset ||
		checkResp.DownloadURL != srv.URL+"/assets/"+stableAsset {
		t.Fatalf("unexpected stable --check payload: %+v", checkResp)
	}

	// 2. Pre-release `--check --pre` picks rolling `nightly` (0.3.0-nightly.20261227 > 0.2.0) and skips drafts
	outBuf.Reset()
	errBuf.Reset()
	if err := Execute([]string{"upgrade", "--check", "--pre"}, nil, &outBuf, &errBuf); err != nil {
		t.Fatalf("upgrade --check --pre failed: %v (stderr=%s)", err, errBuf.String())
	}
	var preResp upgradeCheckResponse
	if err := json.Unmarshal(outBuf.Bytes(), &preResp); err != nil {
		t.Fatalf("decode pre check JSON: %v", err)
	}
	if !preResp.UpdateAvailable || !preResp.Prerelease || preResp.LatestVersion != "0.3.0-nightly.20261227" || preResp.TagName != "nightly" {
		t.Fatalf("unexpected --pre check payload: %+v", preResp)
	}
}

func TestUpgradeSecurityGuards(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	// 1. Agent Run Fail-Closed restriction -> exit code 3 (auth.host_token_required)
	t.Run("agent_run_blocked", func(t *testing.T) {
		t.Setenv("ELLO_RUN_TOKEN", "ert_scoped_token")
		var outBuf, errBuf bytes.Buffer
		err := Execute([]string{"upgrade", "--check"}, nil, &outBuf, &errBuf)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("expected exit 3 in Agent Run, got err=%v stderr=%s", err, errBuf.String())
		}
		prob := decodeProblemDetail(t, errBuf.String())
		if prob.Code != output.CodeAuthHostTokenRequired {
			t.Fatalf("expected auth.host_token_required, got %+v", prob)
		}
	})

	// 2. Non-loopback cleartext HTTP rejected -> exit code 2, AND HTTPS sessions forbid downgrade to loopback HTTP
	t.Run("https_enforced", func(t *testing.T) {
		t.Setenv("ELLO_UPGRADE_API_BASE", "http://releases.example.com/api")
		var outBuf, errBuf bytes.Buffer
		err := Execute([]string{"upgrade", "--check"}, nil, &outBuf, &errBuf)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("expected exit 2 for cleartext non-loopback HTTP, got err=%v stderr=%s", err, errBuf.String())
		}

		// When allowLoopbackHTTP is false (production HTTPS API base), loopback HTTP downgrade must be rejected.
		if _, err := validateUpgradeHTTPSURL("http://127.0.0.1:8080/ello.tar.gz", "asset download_url", false); err == nil {
			t.Fatal("expected HTTPS API mode to refuse loopback http://127.0.0.1 asset downgrade")
		}
		if _, err := validateUpgradeHTTPSURL("http://localhost:8080/ello.tar.gz", "redirect target", false); err == nil {
			t.Fatal("expected HTTPS API mode to refuse loopback http://localhost redirect downgrade")
		}
		if _, err := validateUpgradeHTTPSURL("https://objects.githubusercontent.com/asset.tar.gz", "asset download_url", false); err != nil {
			t.Fatalf("expected valid https asset URL to pass, got %v", err)
		}
	})

	// 2b. Archive decompression size and entry count bombs rejected
	t.Run("archive_limits_enforced", func(t *testing.T) {
		bigTar := buildTestTarGz(t, []struct {
			name     string
			typeflag byte
			linkname string
			body     []byte
		}{
			{name: "junk.txt", body: bytes.Repeat([]byte("A"), 2048)},
			{name: "ello", body: []byte("ok")},
		})
		if _, err := extractTarGzBinariesWithLimits(bigTar, map[string]bool{"ello": true}, 1024, 10); err == nil {
			t.Fatal("expected tar.gz exceeding total decompressed byte ceiling to fail")
		}
		if _, err := extractTarGzBinariesWithLimits(bigTar, map[string]bool{"ello": true}, 64*1024, 1); err == nil {
			t.Fatal("expected tar.gz exceeding entry count ceiling to fail")
		}

		bigZip := buildTestZip(t, []struct {
			name    string
			mode    os.FileMode
			content []byte
		}{
			{name: "a.txt", content: []byte("x")},
			{name: "ello.exe", content: bytes.Repeat([]byte("B"), 2048)},
		})
		if _, err := extractZipBinariesWithLimits(bigZip, map[string]bool{"ello.exe": true}, 1024, 10); err == nil {
			t.Fatal("expected zip exceeding total decompressed byte ceiling to fail")
		}
		if _, err := extractZipBinariesWithLimits(bigZip, map[string]bool{"ello.exe": true}, 64*1024, 1); err == nil {
			t.Fatal("expected zip exceeding entry count ceiling to fail")
		}
	})

	// 3. Zip-Slip traversal and symlink rejection across tar.gz and zip
	t.Run("archive_traversal_and_symlink_blocked", func(t *testing.T) {
		zipSlipTar := buildTestTarGz(t, []struct {
			name     string
			typeflag byte
			linkname string
			body     []byte
		}{
			{name: "../ello", typeflag: tar.TypeReg, body: []byte("evil")},
		})
		if _, err := extractVerifiedBinaries(zipSlipTar, "ello-binaries_0.2.0_linux_amd64.tar.gz", map[string]bool{"ello": true}); err == nil {
			t.Fatal("expected tar.gz zip-slip entry to be rejected")
		}

		symlinkTar := buildTestTarGz(t, []struct {
			name     string
			typeflag byte
			linkname string
			body     []byte
		}{
			{name: "ello", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
		})
		if _, err := extractVerifiedBinaries(symlinkTar, "ello-binaries_0.2.0_darwin_arm64.tar.gz", map[string]bool{"ello": true}); err == nil {
			t.Fatal("expected tar.gz symlink entry to be rejected")
		}

		zipSlipZip := buildTestZip(t, []struct {
			name    string
			mode    os.FileMode
			content []byte
		}{
			{name: `..\..\ello.exe`, mode: 0o755, content: []byte("evil")},
		})
		if _, err := extractVerifiedBinaries(zipSlipZip, "ello-binaries_0.2.0_windows_amd64.zip", map[string]bool{"ello.exe": true}); err == nil {
			t.Fatal("expected zip backslash traversal entry to be rejected")
		}

		symlinkZip := buildTestZip(t, []struct {
			name    string
			mode    os.FileMode
			content []byte
		}{
			{name: "ello.exe", mode: os.ModeSymlink | 0o777, content: []byte("/etc/passwd")},
		})
		if _, err := extractVerifiedBinaries(symlinkZip, "ello-binaries_0.2.0_windows_amd64.zip", map[string]bool{"ello.exe": true}); err == nil {
			t.Fatal("expected zip symlink entry to be rejected")
		}
	})
}

func TestUpgradeTamperedSHA256AbortsWithoutTouchingBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	targetCLI := filepath.Join(binDir, "ello")
	originalBytes := []byte("original-cli-v0.1.0")
	if err := os.WriteFile(targetCLI, originalBytes, 0o755); err != nil {
		t.Fatalf("write original cli: %v", err)
	}

	goodArchive := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		linkname string
		body     []byte
	}{
		{name: "ello", body: []byte("upgraded-cli-v0.2.0")},
		{name: "ello-server", body: []byte("upgraded-server-v0.2.0")},
	})
	tamperedArchive := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		linkname string
		body     []byte
	}{
		{name: "ello", body: []byte("tampered-malicious-binary")},
	})

	assetName := "ello-binaries_0.2.0_darwin_arm64.tar.gz"
	sumsManifest := fmt.Sprintf("%s  %s\n", sha256HexBytes(goodArchive), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				HTMLURL: "https://github.com/LunaY77/ello/releases/tag/v0.2.0",
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: checksumAssetName, BrowserDownloadURL: srv.URL + "/dl/SHA256SUMS.txt"},
				},
			})
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumsManifest))
		case "/dl/" + assetName:
			_, _ = w.Write(tamperedArchive)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	err := rt.HandleError(runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		goos:           "darwin",
		goarch:         "arm64",
		apiBase:        srv.URL,
		executablePath: targetCLI,
	}, "ello upgrade"), "ello upgrade")

	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRuntime {
		t.Fatalf("expected exit 1 on SHA-256 mismatch, got err=%v stderr=%s", err, errBuf.String())
	}
	prob := decodeProblemDetail(t, errBuf.String())
	if prob.Details["reason"] != "checksum_mismatch" {
		t.Fatalf("expected details.reason=checksum_mismatch, got %+v", prob)
	}

	afterBytes, rErr := os.ReadFile(targetCLI)
	if rErr != nil || !bytes.Equal(afterBytes, originalBytes) {
		t.Fatalf("existing binary must remain untouched on checksum mismatch, got %q (err=%v)", string(afterBytes), rErr)
	}
}

func TestUpgradeEndToEndReplaceUnixWindowsAndRunningServerGuard(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	unixArchive := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		linkname string
		body     []byte
	}{
		{name: "ello", body: []byte("new-unix-ello-0.2.0")},
		{name: "ello-server", body: []byte("new-unix-server-0.2.0")},
		{name: "local.ello.serve.plist", body: []byte("<plist/>")},
	})
	winArchive := buildTestZip(t, []struct {
		name    string
		mode    os.FileMode
		content []byte
	}{
		{name: "ello.exe", content: []byte("new-win-ello-0.2.0")},
		{name: "ello-server.exe", content: []byte("new-win-server-0.2.0")},
	})

	unixAsset := "ello-binaries_0.2.0_darwin_arm64.tar.gz"
	winAsset := "ello-binaries_0.2.0_windows_amd64.zip"
	sumsManifest := fmt.Sprintf(
		"%s  %s\n%s *%s\n",
		sha256HexBytes(unixArchive), unixAsset,
		sha256HexBytes(winArchive), winAsset,
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases/tags/v0.2.0", "/repos/LunaY77/ello/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				HTMLURL: "https://github.com/LunaY77/ello/releases/tag/v0.2.0",
				Assets: []githubReleaseAsset{
					{Name: unixAsset, BrowserDownloadURL: srv.URL + "/dl/" + unixAsset},
					{Name: winAsset, BrowserDownloadURL: srv.URL + "/dl/" + winAsset},
					{Name: checksumAssetName, BrowserDownloadURL: srv.URL + "/dl/SHA256SUMS.txt"},
				},
			})
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumsManifest))
		case "/dl/" + unixAsset:
			_, _ = w.Write(unixArchive)
		case "/dl/" + winAsset:
			_, _ = w.Write(winArchive)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// 1. Default Unix upgrade replaces ONLY `ello`, leaving sibling `ello-server` untouched.
	unixDir := filepath.Join(home, "unix-bin")
	if err := os.MkdirAll(unixDir, 0o755); err != nil {
		t.Fatalf("mkdir unix-bin: %v", err)
	}
	unixCLI := filepath.Join(unixDir, "ello")
	unixServer := filepath.Join(unixDir, "ello-server")
	if err := os.WriteFile(unixCLI, []byte("old-ello"), 0o755); err != nil {
		t.Fatalf("write unix cli: %v", err)
	}
	if err := os.WriteFile(unixServer, []byte("old-server"), 0o755); err != nil {
		t.Fatalf("write unix server: %v", err)
	}

	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	if err := runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		goos:           "darwin",
		goarch:         "arm64",
		apiBase:        srv.URL,
		executablePath: unixCLI,
	}, "ello upgrade"); err != nil {
		t.Fatalf("default unix upgrade failed: %v", err)
	}
	gotCLI, _ := os.ReadFile(unixCLI)
	gotSrv, _ := os.ReadFile(unixServer)
	if string(gotCLI) != "new-unix-ello-0.2.0" || string(gotSrv) != "old-server" {
		t.Fatalf("expected only ello updated, got cli=%q server=%q", string(gotCLI), string(gotSrv))
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(unixCLI)
		if err != nil || fi.Mode().Perm() != 0o755 {
			t.Fatalf("expected 0755 permissions on replaced unix cli, got mode=%v err=%v", fi.Mode().Perm(), err)
		}
	}

	// 2. `--all` refuses cleanly with exit code 5 (common.resource_busy) when local ello-server is running.
	outBuf.Reset()
	errBuf.Reset()
	err := rt.HandleError(runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		all:            true,
		version:        "v0.2.0",
		goos:           "darwin",
		goarch:         "arm64",
		apiBase:        srv.URL,
		executablePath: unixCLI,
		isServerActive: func(context.Context, *cobra.Command, *clictx.Runtime) (bool, string) {
			return true, "pid=4242 url=http://127.0.0.1:18421"
		},
	}, "ello upgrade --all"), "ello upgrade --all")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitConflict {
		t.Fatalf("expected exit 5 when ello-server is running, got err=%v stderr=%s", err, errBuf.String())
	}
	prob := decodeProblemDetail(t, errBuf.String())
	if prob.Code != output.CodeResourceBusy || !strings.Contains(prob.Hint, "Stop ello-server") {
		t.Fatalf("expected common.resource_busy with stop hint, got %+v", prob)
	}

	// 3. `--all` updates BOTH `ello` and `ello-server` once local daemon is stopped.
	outBuf.Reset()
	errBuf.Reset()
	if err := runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		all:            true,
		version:        "v0.2.0",
		goos:           "darwin",
		goarch:         "arm64",
		apiBase:        srv.URL,
		executablePath: unixCLI,
		isServerActive: func(context.Context, *cobra.Command, *clictx.Runtime) (bool, string) {
			return false, ""
		},
	}, "ello upgrade --all"); err != nil {
		t.Fatalf("unix upgrade --all failed: %v", err)
	}
	gotSrv, _ = os.ReadFile(unixServer)
	if string(gotSrv) != "new-unix-server-0.2.0" {
		t.Fatalf("expected ello-server updated to 0.2.0, got %q", string(gotSrv))
	}

	// 4. Windows `.exe` -> `.exe.old` rotation and stale `.old` cleanup.
	winDir := filepath.Join(home, "win-bin")
	if err := os.MkdirAll(winDir, 0o755); err != nil {
		t.Fatalf("mkdir win-bin: %v", err)
	}
	winCLI := filepath.Join(winDir, "ello.exe")
	winCLIStaleOld := winCLI + ".old"
	winServer := filepath.Join(winDir, "ello-server.exe")
	if err := os.WriteFile(winCLI, []byte("old-win-cli"), 0o755); err != nil {
		t.Fatalf("write win cli: %v", err)
	}
	if err := os.WriteFile(winCLIStaleOld, []byte("stale-old-cli"), 0o755); err != nil {
		t.Fatalf("write stale old: %v", err)
	}
	if err := os.WriteFile(winServer, []byte("old-win-server"), 0o755); err != nil {
		t.Fatalf("write win server: %v", err)
	}

	outBuf.Reset()
	errBuf.Reset()
	if err := runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		all:            true,
		goos:           "windows",
		goarch:         "amd64",
		apiBase:        srv.URL,
		executablePath: winCLI,
		isServerActive: func(context.Context, *cobra.Command, *clictx.Runtime) (bool, string) {
			return false, ""
		},
	}, "ello upgrade --all"); err != nil {
		t.Fatalf("windows upgrade --all failed: %v", err)
	}
	gotWinCLI, _ := os.ReadFile(winCLI)
	gotWinOld, _ := os.ReadFile(winCLIStaleOld)
	gotWinSrv, _ := os.ReadFile(winServer)
	if string(gotWinCLI) != "new-win-ello-0.2.0" || string(gotWinOld) != "old-win-cli" || string(gotWinSrv) != "new-win-server-0.2.0" {
		t.Fatalf("unexpected windows rotation result: cli=%q old=%q srv=%q", string(gotWinCLI), string(gotWinOld), string(gotWinSrv))
	}
	if _, err := os.Stat(winServer + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stopped server .old backup to be cleaned up immediately, stat err=%v", err)
	}
}

func TestUpgradeNightlyVersionProgressionAndIdempotentTagCheck(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	nightlyAsset42 := "ello-binaries_0.1.1-nightly.20261227.42_darwin_arm64.tar.gz"
	nightlyAsset43 := "ello-binaries_0.1.1-nightly.20261227.43_darwin_arm64.tar.gz"

	activeAsset := nightlyAsset42
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases/tags/nightly":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:    "nightly",
				HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/nightly",
				Prerelease: true,
				Assets: []githubReleaseAsset{
					{Name: activeAsset, BrowserDownloadURL: srv.URL + "/dl/" + activeAsset},
				},
			})
		case "/repos/LunaY77/ello/releases":
			_ = json.NewEncoder(w).Encode([]githubRelease{
				{
					TagName:    "v0.1.0",
					HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/v0.1.0",
					Prerelease: false,
					Assets: []githubReleaseAsset{
						{Name: "ello-binaries_0.1.0_darwin_arm64.tar.gz", BrowserDownloadURL: srv.URL + "/dl/v0.1.0"},
					},
				},
				{
					TagName:    "nightly",
					HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/nightly",
					Prerelease: true,
					Assets: []githubReleaseAsset{
						{Name: activeAsset, BrowserDownloadURL: srv.URL + "/dl/" + activeAsset},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// 1. Base 0.1.0 -> 0.1.1-nightly.20261227.42 reports update_available=true.
	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	if err := runUpgrade(context.Background(), nil, rt, upgradeOptions{
		checkOnly:  true,
		prerelease: true,
		repo:       defaultUpgradeRepo,
		goos:       "darwin",
		goarch:     "arm64",
		apiBase:    srv.URL,
	}, "ello upgrade --check --pre"); err != nil {
		t.Fatalf("0.1.0 -> nightly.42 check failed: %v", err)
	}
	var r1 upgradeCheckResponse
	if err := json.Unmarshal(outBuf.Bytes(), &r1); err != nil {
		t.Fatalf("decode r1: %v", err)
	}
	if !r1.UpdateAvailable || r1.LatestVersion != "0.1.1-nightly.20261227.42" {
		t.Fatalf("expected update_available=true for 0.1.0 -> 0.1.1-nightly.20261227.42, got %+v", r1)
	}

	// 2. Same-version installed nightly with `--version nightly` reports update_available=false.
	outBuf.Reset()
	errBuf.Reset()
	rtSame := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.1-nightly.20261227.42")
	if err := runUpgrade(context.Background(), nil, rtSame, upgradeOptions{
		checkOnly: true,
		version:   "nightly",
		repo:      defaultUpgradeRepo,
		goos:      "darwin",
		goarch:    "arm64",
		apiBase:   srv.URL,
	}, "ello upgrade --check --version nightly"); err != nil {
		t.Fatalf("same-version --version nightly check failed: %v", err)
	}
	var r2 upgradeCheckResponse
	if err := json.Unmarshal(outBuf.Bytes(), &r2); err != nil {
		t.Fatalf("decode r2: %v", err)
	}
	if r2.UpdateAvailable {
		t.Fatalf("expected update_available=false when already on 0.1.1-nightly.20261227.42, got %+v", r2)
	}

	// 3. Same-day monotonic run 42 -> 43 reports update_available=true.
	activeAsset = nightlyAsset43
	outBuf.Reset()
	errBuf.Reset()
	if err := runUpgrade(context.Background(), nil, rtSame, upgradeOptions{
		checkOnly:  true,
		prerelease: true,
		repo:       defaultUpgradeRepo,
		goos:       "darwin",
		goarch:     "arm64",
		apiBase:    srv.URL,
	}, "ello upgrade --check --pre"); err != nil {
		t.Fatalf("nightly.42 -> nightly.43 check failed: %v", err)
	}
	var r3 upgradeCheckResponse
	if err := json.Unmarshal(outBuf.Bytes(), &r3); err != nil {
		t.Fatalf("decode r3: %v", err)
	}
	if !r3.UpdateAvailable || r3.LatestVersion != "0.1.1-nightly.20261227.43" {
		t.Fatalf("expected update_available=true for run 42 -> 43, got %+v", r3)
	}
}

func TestUpgradePreFallbackToNightlyTagEndpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	nightlyAsset := "ello-binaries_0.1.1-nightly.20261227.42_darwin_arm64.tar.gz"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases":
			// Simulate /releases page containing only older stable release without nightly.
			_ = json.NewEncoder(w).Encode([]githubRelease{
				{
					TagName:    "v0.1.0",
					HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/v0.1.0",
					Prerelease: false,
					Assets: []githubReleaseAsset{
						{Name: "ello-binaries_0.1.0_darwin_arm64.tar.gz", BrowserDownloadURL: srv.URL + "/dl/v0.1.0"},
					},
				},
			})
		case "/repos/LunaY77/ello/releases/tags/nightly":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:    "nightly",
				HTMLURL:    "https://github.com/LunaY77/ello/releases/tag/nightly",
				Prerelease: true,
				Assets: []githubReleaseAsset{
					{Name: nightlyAsset, BrowserDownloadURL: srv.URL + "/dl/" + nightlyAsset},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	if err := runUpgrade(context.Background(), nil, rt, upgradeOptions{
		checkOnly:  true,
		prerelease: true,
		repo:       defaultUpgradeRepo,
		goos:       "darwin",
		goarch:     "arm64",
		apiBase:    srv.URL,
	}, "ello upgrade --check --pre"); err != nil {
		t.Fatalf("--pre nightly fallback failed: %v", err)
	}
	var res upgradeCheckResponse
	if err := json.Unmarshal(outBuf.Bytes(), &res); err != nil {
		t.Fatalf("decode res: %v", err)
	}
	if !res.UpdateAvailable || res.TagName != "nightly" || res.LatestVersion != "0.1.1-nightly.20261227.42" {
		t.Fatalf("expected nightly 0.1.1-nightly.20261227.42 from fallback tag query, got %+v", res)
	}
}

func TestUpgradeArchiveDirectoryAndErrorCodeHardening(t *testing.T) {
	// 1. Unsafe directory entries (absolute, Windows drive-qualified, traversal) must be rejected in both tar.gz and zip.
	badDirs := []string{"/etc/", "C:/Windows/", "../escape/", "/"}
	for _, dirName := range badDirs {
		var tarBuf bytes.Buffer
		gzw := gzip.NewWriter(&tarBuf)
		tw := tar.NewWriter(gzw)
		if err := tw.WriteHeader(&tar.Header{Name: dirName, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatalf("write tar dir %q: %v", dirName, err)
		}
		if err := tw.Close(); err != nil {
			t.Fatalf("close tar: %v", err)
		}
		if err := gzw.Close(); err != nil {
			t.Fatalf("close gzip: %v", err)
		}
		if _, err := extractTarGzBinaries(tarBuf.Bytes(), map[string]bool{"ello": true}); err == nil {
			t.Fatalf("expected tar directory %q to be rejected", dirName)
		}

		var zipBuf bytes.Buffer
		zw := zip.NewWriter(&zipBuf)
		hdr := &zip.FileHeader{Name: dirName, Method: zip.Store}
		hdr.SetMode(os.ModeDir | 0o755)
		if _, err := zw.CreateHeader(hdr); err != nil {
			t.Fatalf("write zip dir %q: %v", dirName, err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("close zip: %v", err)
		}
		if _, err := extractZipBinaries(zipBuf.Bytes(), map[string]bool{"ello": true}); err == nil {
			t.Fatalf("expected zip directory %q to be rejected", dirName)
		}
	}

	// 2. Upstream archive decompression & entry-count limits must report output.CodeUpstreamError (not CodePayloadTooLarge).
	bigTar := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		linkname string
		body     []byte
	}{
		{name: "ello", typeflag: tar.TypeReg, body: bytes.Repeat([]byte("A"), 2048)},
	})
	_, err := extractTarGzBinariesWithLimits(bigTar, map[string]bool{"ello": true}, 1024, 10)
	if err == nil {
		t.Fatal("expected tar size limit error")
	}
	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	_ = rt.HandleError(err, "ello upgrade")
	prob := decodeProblemDetail(t, errBuf.String())
	if prob.Code != output.CodeUpstreamError {
		t.Fatalf("expected %s for upstream archive limit, got %+v", output.CodeUpstreamError, prob)
	}

	// 3. CheckRedirect must strip Authorization on scheme/host mismatch and block HTTPS->HTTP downgrade.
	client := newUpgradeHTTPClient("https", "api.github.com", false)
	prevReq, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/LunaY77/ello/releases/latest", nil)
	prevReq.Header.Set("Authorization", "Bearer secret-token")

	downgradeReq, _ := http.NewRequest(http.MethodGet, "http://api.github.com/repos/LunaY77/ello/releases/latest", nil)
	downgradeReq.Header.Set("Authorization", "Bearer secret-token")
	if err := client.CheckRedirect(downgradeReq, []*http.Request{prevReq}); err == nil {
		t.Fatal("expected HTTPS->HTTP redirect downgrade to be rejected")
	}

	crossHostReq, _ := http.NewRequest(http.MethodGet, "https://objects.githubusercontent.com/asset.tar.gz", nil)
	crossHostReq.Header.Set("Authorization", "Bearer secret-token")
	if err := client.CheckRedirect(crossHostReq, []*http.Request{prevReq}); err != nil {
		t.Fatalf("expected HTTPS cross-host asset redirect to succeed, got %v", err)
	}
	if got := crossHostReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("expected Authorization header to be stripped on cross-host redirect, got %q", got)
	}

	// Even when allowLoopbackHTTP is true, CheckRedirect must block HTTPS->HTTP downgrade and strip auth on scheme mismatch.
	loopbackClient := newUpgradeHTTPClient("https", "127.0.0.1:8443", true)
	loopbackPrev, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:8443/api", nil)
	loopbackDowngrade, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8443/dl", nil)
	loopbackDowngrade.Header.Set("Authorization", "Bearer secret-token")
	if err := loopbackClient.CheckRedirect(loopbackDowngrade, []*http.Request{loopbackPrev}); err == nil {
		t.Fatal("expected HTTPS->HTTP downgrade on loopback to be rejected")
	}

	// 4. resolveTargetCLIExecutable ignores any ELLO_UPGRADE_TARGET_BIN env var.
	hijackPath := filepath.Join(t.TempDir(), "hijack-bin")
	t.Setenv("ELLO_UPGRADE_TARGET_BIN", hijackPath)
	resolved, err := resolveTargetCLIExecutable("")
	if err != nil {
		t.Fatalf("resolveTargetCLIExecutable failed: %v", err)
	}
	if resolved == hijackPath {
		t.Fatalf("resolveTargetCLIExecutable must not honor ELLO_UPGRADE_TARGET_BIN (%q)", hijackPath)
	}
}

func TestUpgradeRejectsBundledDesktopAppPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	appBinDir := filepath.Join(home, "Applications", "Ello.app", "Contents", "Resources", "bin", "darwin-arm64")
	if err := os.MkdirAll(appBinDir, 0o755); err != nil {
		t.Fatalf("mkdir app bundle bin dir: %v", err)
	}
	bundledCLI := filepath.Join(appBinDir, "ello")
	if err := os.WriteFile(bundledCLI, []byte("signed-app-cli"), 0o755); err != nil {
		t.Fatalf("write bundled cli: %v", err)
	}

	tarPayload := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		linkname string
		body     []byte
	}{
		{name: "ello", typeflag: tar.TypeReg, body: []byte("new-cli")},
	})
	tarSum := sha256.Sum256(tarPayload)
	assetName := "ello-binaries_0.2.0_darwin_arm64.tar.gz"
	sums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(tarSum[:]), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: checksumAssetName, BrowserDownloadURL: srv.URL + "/dl/" + checksumAssetName},
				},
			})
		case "/dl/" + checksumAssetName:
			_, _ = w.Write([]byte(sums))
		case "/dl/" + assetName:
			_, _ = w.Write(tarPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// 1. Direct path inside Ello.app/Contents/... must be rejected with common.policy_blocked.
	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	err := rt.HandleError(runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		goos:           "darwin",
		goarch:         "arm64",
		apiBase:        srv.URL,
		executablePath: bundledCLI,
	}, "ello upgrade"), "ello upgrade")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected policy_blocked exit 3 for .app bundle path, got err=%v stderr=%s", err, errBuf.String())
	}
	prob := decodeProblemDetail(t, errBuf.String())
	if prob.Code != output.CodePolicyBlocked {
		t.Fatalf("expected %s, got %+v", output.CodePolicyBlocked, prob)
	}
	gotBytes, _ := os.ReadFile(bundledCLI)
	if string(gotBytes) != "signed-app-cli" {
		t.Fatalf("bundled app binary must remain untouched, got %q", string(gotBytes))
	}

	// 2. Symlink in user bin pointing into Ello.app/Contents/... must ALSO be rejected.
	if runtime.GOOS != "windows" {
		symlinkCLI := filepath.Join(home, "ello-link")
		if err := os.Symlink(bundledCLI, symlinkCLI); err != nil {
			t.Fatalf("create symlink: %v", err)
		}
		outBuf.Reset()
		errBuf.Reset()
		err = rt.HandleError(runUpgrade(context.Background(), nil, rt, upgradeOptions{
			repo:           defaultUpgradeRepo,
			goos:           "darwin",
			goarch:         "arm64",
			apiBase:        srv.URL,
			executablePath: symlinkCLI,
		}, "ello upgrade"), "ello upgrade")
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("expected policy_blocked exit 3 for symlink to .app bundle, got err=%v", err)
		}
	}

	// 3. Packaged Windows resources/bin/win32-x64/ path is also detected.
	if !isBundledDesktopAppPath(filepath.Join(home, "Ello", "resources", "bin", "win32-x64", "ello.exe")) {
		t.Fatal("expected packaged resources/bin/win32-x64/ path to be flagged as bundled desktop app binary")
	}
}

func TestUpgradeAllRollbackOnSecondBinaryFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	cliPath := filepath.Join(binDir, "ello")
	srvPath := filepath.Join(binDir, "ello-server")
	if err := os.WriteFile(cliPath, []byte("old-cli-0.1.0"), 0o755); err != nil {
		t.Fatalf("write old cli: %v", err)
	}
	if err := os.WriteFile(srvPath, []byte("old-server-0.1.0"), 0o755); err != nil {
		t.Fatalf("write old server: %v", err)
	}

	tarPayload := buildTestTarGz(t, []struct {
		name     string
		typeflag byte
		linkname string
		body     []byte
	}{
		{name: "ello", typeflag: tar.TypeReg, body: []byte("new-cli-0.2.0")},
		{name: "ello-server", typeflag: tar.TypeReg, body: []byte("new-server-0.2.0")},
	})
	tarSum := sha256.Sum256(tarPayload)
	assetName := "ello-binaries_0.2.0_darwin_arm64.tar.gz"
	sums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(tarSum[:]), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/LunaY77/ello/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: checksumAssetName, BrowserDownloadURL: srv.URL + "/dl/" + checksumAssetName},
				},
			})
		case "/dl/" + checksumAssetName:
			_, _ = w.Write([]byte(sums))
		case "/dl/" + assetName:
			_, _ = w.Write(tarPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	realCLIPath := cliPath
	if resolved, rErr := filepath.EvalSymlinks(cliPath); rErr == nil {
		realCLIPath = resolved
	}

	// Fail installing the second binary (`ello`) AFTER `ello-server` was already swapped in.
	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	err := runUpgrade(context.Background(), nil, rt, upgradeOptions{
		repo:           defaultUpgradeRepo,
		all:            true,
		goos:           "darwin",
		goarch:         "arm64",
		apiBase:        srv.URL,
		executablePath: cliPath,
		isServerActive: func(context.Context, *cobra.Command, *clictx.Runtime) (bool, string) {
			return false, ""
		},
		renameFile: func(oldPath, newPath string) error {
			if (newPath == cliPath || newPath == realCLIPath) && strings.Contains(filepath.Base(oldPath), ".ello-upgrade-") {
				return errors.New("simulated EIO replacing cli binary")
			}
			return os.Rename(oldPath, newPath)
		},
	}, "ello upgrade --all")
	if err == nil {
		t.Fatal("expected error when second binary swap fails")
	}

	gotSrv, _ := os.ReadFile(srvPath)
	gotCLI, _ := os.ReadFile(cliPath)
	if string(gotSrv) != "old-server-0.1.0" {
		t.Fatalf("expected ello-server to roll back to old-server-0.1.0, got %q", string(gotSrv))
	}
	if string(gotCLI) != "old-cli-0.1.0" {
		t.Fatalf("expected ello to remain old-cli-0.1.0, got %q", string(gotCLI))
	}

	entries, _ := os.ReadDir(binDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ello-upgrade-") || strings.HasSuffix(e.Name(), ".old") {
			t.Fatalf("unexpected leftover temp/backup file after rollback: %s", e.Name())
		}
	}
}

func TestUpgradeOldBackupFallbackLockProbeAndCorruptArchives(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	// 1. Blocked/non-regular `.old` (directory) must NOT be deleted and upgrade falls back to unique `.<pid>.<ts>.old`.
	winDir := filepath.Join(home, "win-fallback")
	if err := os.MkdirAll(winDir, 0o755); err != nil {
		t.Fatalf("mkdir winDir: %v", err)
	}
	winCLI := filepath.Join(winDir, "ello.exe")
	winSrv := filepath.Join(winDir, "ello-server.exe")
	blockingOldDir := winCLI + ".old"
	if err := os.MkdirAll(blockingOldDir, 0o755); err != nil {
		t.Fatalf("mkdir blocking .old dir: %v", err)
	}
	if err := os.WriteFile(winCLI, []byte("old-win-cli"), 0o755); err != nil {
		t.Fatalf("write winCLI: %v", err)
	}
	if err := os.WriteFile(winSrv, []byte("old-win-srv"), 0o755); err != nil {
		t.Fatalf("write winSrv: %v", err)
	}

	// 1a. Windows lock probe on running ello-server.exe blocks cleanly with CodeResourceBusy before touching files.
	lockErr := applyExecutableUpgrades(
		[]executableUpgradeTarget{
			{Path: winSrv, NewBytes: []byte("new-win-srv"), IsServer: true},
			{Path: winCLI, NewBytes: []byte("new-win-cli"), IsServer: false},
		},
		"windows",
		nil,
		func(targetPath string) error {
			if targetPath == winSrv {
				return errors.New("ERROR_SHARING_VIOLATION")
			}
			return nil
		},
	)
	if lockErr == nil {
		t.Fatal("expected lock probe to reject locked Windows server executable")
	}
	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{JSONMode: true}, "0.1.0")
	_ = rt.HandleError(lockErr, "ello upgrade --all")
	prob := decodeProblemDetail(t, errBuf.String())
	if prob.Code != output.CodeResourceBusy {
		t.Fatalf("expected %s on locked Windows server, got %+v", output.CodeResourceBusy, prob)
	}

	// 1b. With server unlocked, upgrade falls back to unique backup name while keeping the blocking directory intact.
	if err := applyExecutableUpgrades(
		[]executableUpgradeTarget{
			{Path: winSrv, NewBytes: []byte("new-win-srv"), IsServer: true},
			{Path: winCLI, NewBytes: []byte("new-win-cli"), IsServer: false},
		},
		"windows",
		nil,
		func(string) error { return nil },
	); err != nil {
		t.Fatalf("applyExecutableUpgrades with blocked .old dir failed: %v", err)
	}
	fi, err := os.Stat(blockingOldDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("blocking non-regular .old directory must never be removed, err=%v", err)
	}
	entries, _ := os.ReadDir(winDir)
	foundUniqueOld := false
	for _, e := range entries {
		if isMatchingOldBackupName("ello.exe", e.Name()) && e.Name() != "ello.exe.old" {
			foundUniqueOld = true
		}
	}
	if !foundUniqueOld {
		t.Fatalf("expected unique fallback backup ello.exe.<pid>.<ts>.old in %v", entries)
	}

	// Subsequent cleanup removes only regular unique `.old` backups and still preserves the directory.
	cleanupStaleOldBackups(winCLI)
	fi, err = os.Stat(blockingOldDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("cleanupStaleOldBackups must preserve non-regular .old dir, err=%v", err)
	}
	entries, _ = os.ReadDir(winDir)
	for _, e := range entries {
		if isMatchingOldBackupName("ello.exe", e.Name()) && e.Name() != "ello.exe.old" {
			t.Fatalf("expected unique regular backup %s to be cleaned up", e.Name())
		}
	}

	// 2. Truncated/corrupt tar.gz and zip archives fail cleanly with zero writes to target binary.
	targetBin := filepath.Join(home, "safe-bin", "ello")
	if err := os.MkdirAll(filepath.Dir(targetBin), 0o755); err != nil {
		t.Fatalf("mkdir safe-bin: %v", err)
	}
	if err := os.WriteFile(targetBin, []byte("original-intact"), 0o755); err != nil {
		t.Fatalf("write targetBin: %v", err)
	}
	for _, tc := range []struct {
		name      string
		assetName string
		payload   []byte
	}{
		{"truncated_targz", "ello-binaries_0.2.0_darwin_arm64.tar.gz", []byte{0x1f, 0x8b, 0x08, 0x00, 0x00}},
		{"truncated_zip", "ello-binaries_0.2.0_windows_amd64.zip", []byte("PK\x03\x04corrupt-truncated")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := extractVerifiedBinaries(tc.payload, tc.assetName, map[string]bool{"ello": true}); err == nil {
				t.Fatalf("expected corrupt %s archive to fail extraction", tc.name)
			}
			got, _ := os.ReadFile(targetBin)
			if string(got) != "original-intact" {
				t.Fatalf("corrupt archive must not touch target binary, got %q", string(got))
			}
		})
	}
}

func TestDetectActiveLocalServerCustomEndpointAndUDS(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_DATA_DIR", filepath.Join(home, ".ello"))

	healthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(healthSrv.Close)

	// 1. Custom ELLO_URL environment variable detected even without server.json.
	t.Setenv("ELLO_URL", healthSrv.URL)
	var outBuf, errBuf bytes.Buffer
	rt := clictx.NewRuntime(&outBuf, &errBuf, &clictx.GlobalFlags{}, "0.1.0")
	active, detail := detectActiveLocalServer(context.Background(), nil, rt)
	if !active || !strings.Contains(detail, healthSrv.URL) {
		t.Fatalf("expected active server via ELLO_URL %s, got active=%v detail=%q", healthSrv.URL, active, detail)
	}

	// 2. Explicit --base-url flag takes precedence over stale ELLO_URL.
	t.Setenv("ELLO_URL", "http://127.0.0.1:1")
	flags := &clictx.GlobalFlags{BaseURL: healthSrv.URL}
	rtFlag := clictx.NewRuntime(&outBuf, &errBuf, flags, "0.1.0")
	cmd := &cobra.Command{Use: "upgrade"}
	cmd.Flags().StringVar(&flags.BaseURL, "base-url", "", "")
	if err := cmd.Flags().Set("base-url", healthSrv.URL); err != nil {
		t.Fatalf("set --base-url flag: %v", err)
	}
	active, detail = detectActiveLocalServer(context.Background(), cmd, rtFlag)
	if !active || !strings.Contains(detail, healthSrv.URL) {
		t.Fatalf("expected active server via --base-url %s, got active=%v detail=%q", healthSrv.URL, active, detail)
	}

	// 3. Unix Domain Socket (unix://) /healthz probe (Unix only).
	if runtime.GOOS != "windows" {
		// Use a short socket path under os.TempDir() to stay below macOS 104-byte sun_path limit.
		sockDir, err := os.MkdirTemp("", "ello-uds-")
		if err != nil {
			t.Fatalf("mkdirtemp uds: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sockPath := filepath.Join(sockDir, "s.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatalf("listen unix: %v", err)
		}
		udsSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/healthz" {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}),
		}
		go func() { _ = udsSrv.Serve(ln) }()
		t.Cleanup(func() { _ = udsSrv.Close() })

		udsURL := "unix://" + sockPath
		t.Setenv("ELLO_URL", udsURL)
		active, detail = detectActiveLocalServer(context.Background(), nil, rt)
		if !active || !strings.Contains(detail, udsURL) {
			t.Fatalf("expected active server via UDS %s, got active=%v detail=%q", udsURL, active, detail)
		}
	}
}
