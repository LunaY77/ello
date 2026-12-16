package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// Visual artifact safety limits aligned with the session visual scratch contract.
const (
	VisualMaxHTMLBytes       = 512 * 1024
	VisualMaxImageBytes      = 8 * 1024 * 1024
	VisualMaxPageImagesBytes = 16 * 1024 * 1024
	VisualMaxPageImagesCount = 32
	VisualMaxFilenameLen     = 180
)

var imgSrcRe = regexp.MustCompile(`(?i)(<img\b[^>]*?\bsrc\s*=\s*)(?:"([^"]+)"|'([^']+)')`)

// VisualScratchService enforces os.Root confinement, ancestor symlink/NTFS
// Junction rejection, magic-byte MIME verification, and size budgets for
// GET /v1/sessions/{sid}/visuals/{filename} and /visuals/image.
type VisualScratchService struct {
	elloHome string
}

// NewVisualScratchService creates a VisualScratchService rooted under elloHome.
func NewVisualScratchService(elloHome string) *VisualScratchService {
	abs, err := filepath.Abs(elloHome)
	if err != nil {
		abs = filepath.Clean(elloHome)
	}
	return &VisualScratchService{elloHome: abs}
}

// ScratchDirFor returns `<ello_home>/chat-scratch/<sha256(session_id)[:32]>`.
func (v *VisualScratchService) ScratchDirFor(sessionID string) (string, error) {
	clean := strings.TrimSpace(sessionID)
	if clean == "" {
		return "", errno.VisualInvalidRequest.WithMessage("Session ID must not be empty.")
	}
	sum := sha256.Sum256([]byte(clean))
	digest := hex.EncodeToString(sum[:])[:32]
	return filepath.Join(v.elloHome, "chat-scratch", digest), nil
}

// EnsureScratchDir creates the 0700 session scratch directory idempotently.
func (v *VisualScratchService) EnsureScratchDir(sessionID string) (string, error) {
	chatRoot := filepath.Join(v.elloHome, "chat-scratch")
	if err := os.MkdirAll(chatRoot, 0o700); err != nil {
		return "", fmt.Errorf("create chat-scratch root: %w", err)
	}
	dir, err := v.ScratchDirFor(sessionID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create session scratch dir: %w", err)
	}
	return dir, nil
}

// ValidateVisualFilename strictly validates a bare `.html` visual filename.
func ValidateVisualFilename(raw string) (string, error) {
	if raw == "" || len(raw) > VisualMaxFilenameLen {
		return "", errno.VisualInvalidRequest.WithMessage(fmt.Sprintf("Invalid visual filename length: %q", raw))
	}
	if strings.HasPrefix(raw, " ") || strings.HasSuffix(raw, " ") || strings.HasSuffix(raw, ".") || strings.TrimSpace(raw) != raw {
		return "", errno.VisualInvalidRequest.WithMessage(fmt.Sprintf("Visual filename has forbidden leading/trailing char: %q", raw))
	}
	if strings.ContainsAny(raw, "/\\:\x00") || strings.Contains(raw, "..") || !strings.HasSuffix(raw, ".html") {
		return "", errno.VisualInvalidRequest.WithMessage(fmt.Sprintf("Visual filename must be a bare .html filename: %q", raw))
	}
	if isWindowsReservedName(raw) {
		return "", errno.VisualInvalidRequest.WithMessage(fmt.Sprintf("Visual filename uses reserved device name: %q", raw))
	}
	stem := strings.TrimSuffix(raw, ".html")
	runes := []rune(stem)
	if len(runes) == 0 || (!unicode.IsLetter(runes[0]) && !unicode.IsNumber(runes[0])) {
		return "", errno.VisualInvalidRequest.WithMessage(fmt.Sprintf("Visual filename must start with a letter or digit: %q", raw))
	}
	for _, r := range runes[1:] {
		if r == '.' || r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) {
			continue
		}
		return "", errno.VisualInvalidRequest.WithMessage(fmt.Sprintf("Visual filename contains disallowed characters: %q", raw))
	}
	return raw, nil
}

// SniffImageMIME sniffs the real image MIME type strictly from magic bytes
// (never trusting file extensions).
func SniffImageMIME(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) {
		return "image/jpeg"
	}
	if bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		return "image/gif"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	if bytes.HasPrefix(data, []byte("BM")) {
		return "image/bmp"
	}
	if bytes.HasPrefix(data, []byte{0x00, 0x00, 0x01, 0x00}) {
		return "image/x-icon"
	}
	if len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) {
		brand := string(data[8:12])
		if brand == "avif" || brand == "avis" || brand == "mif1" {
			return "image/avif"
		}
	}
	return ""
}

// ReadVisualHTML reads an isolated `.html` visual card strictly inside the
// session's scratch os.Root, inlines authorized local images up to budget, and
// returns the combined SHA-256 revision.
func (v *VisualScratchService) ReadVisualHTML(
	sessionID, filename string,
	workspaceRoots []string,
) (*VisualResponse, error) {
	cleanName, err := ValidateVisualFilename(filename)
	if err != nil {
		return nil, err
	}
	scratch, err := v.ScratchDirFor(sessionID)
	if err != nil {
		return nil, err
	}
	rawBytes, htmlRev, _, err := readConfinedRegularFile(scratch, []string{cleanName}, VisualMaxHTMLBytes, "session_visual")
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(rawBytes) {
		return nil, errno.VisualInvalidRequest.WithMessage("Visual HTML file must be valid UTF-8 text.")
	}
	allowedRoots := append([]string{scratch}, workspaceRoots...)
	hydratedHTML, localImages, imgDigest, err := hydrateLocalImages(string(rawBytes), allowedRoots)
	if err != nil {
		return nil, err
	}
	combinedRev := htmlRev
	if len(localImages) > 0 {
		h := sha256.Sum256([]byte(htmlRev + ":" + imgDigest))
		combinedRev = hex.EncodeToString(h[:])
	}
	return &VisualResponse{
		Filename:       cleanName,
		HTML:           hydratedHTML,
		Revision:       combinedRev,
		HasLocalImages: len(localImages) > 0,
		LocalImages:    localImages,
	}, nil
}

// ReadVisualImage safely reads a single local image within the session scratch
// or authorized workspace roots, rejecting symlinks/NTFS Junctions and
// non-image magic bytes.
func (v *VisualScratchService) ReadVisualImage(
	sessionID, rawPath string,
	workspaceRoots []string,
) (*SafeImageReadResult, error) {
	scratch, err := v.ScratchDirFor(sessionID)
	if err != nil {
		return nil, err
	}
	allowedRoots := append([]string{scratch}, workspaceRoots...)
	return readVisualImageFromRoots(rawPath, allowedRoots, VisualMaxImageBytes)
}

func readVisualImageFromRoots(rawPath string, allowedRoots []string, maxBytes int) (*SafeImageReadResult, error) {
	rootDir, relParts, err := resolveImageRootAndParts(rawPath, allowedRoots)
	if err != nil {
		return nil, err
	}
	data, rev, resolved, err := readConfinedRegularFile(rootDir, relParts, maxBytes, "visual_image")
	if err != nil {
		return nil, err
	}
	mime := SniffImageMIME(data)
	if mime == "" {
		return nil, errno.VisualUnsupportedMedia.WithMessage(
			fmt.Sprintf("Unsupported or unrecognized image magic bytes for %q.", rawPath),
		)
	}
	return &SafeImageReadResult{
		Content:      data,
		MediaType:    mime,
		Revision:     rev,
		ResolvedPath: resolved,
	}, nil
}

func hydrateLocalImages(html string, allowedRoots []string) (string, map[string]string, string, error) {
	hydrated := make(map[string]string)
	totalBytes := 0
	hasher := sha256.New()

	matches := imgSrcRe.FindAllStringSubmatchIndex(html, -1)
	if len(matches) == 0 {
		return html, hydrated, "", nil
	}

	var b strings.Builder
	lastEnd := 0
	for _, m := range matches {
		b.WriteString(html[lastEnd:m[0]])
		prefix := html[m[2]:m[3]]
		quote := `"`
		rawSrc := ""
		if m[4] >= 0 {
			rawSrc = html[m[4]:m[5]]
		} else if m[6] >= 0 {
			quote = `'`
			rawSrc = html[m[6]:m[7]]
		}
		if !isLocalImgSrc(rawSrc) {
			b.WriteString(html[m[0]:m[1]])
			lastEnd = m[1]
			continue
		}
		if existing, ok := hydrated[rawSrc]; ok {
			b.WriteString(prefix + quote + existing + quote)
			lastEnd = m[1]
			continue
		}
		if len(hydrated) >= VisualMaxPageImagesCount {
			return "", nil, "", errno.VisualPayloadTooLarge.WithMessage(
				fmt.Sprintf("Visual card exceeds maximum %d embedded local images.", VisualMaxPageImagesCount),
			)
		}
		img, err := readVisualImageFromRoots(rawSrc, allowedRoots, VisualMaxImageBytes)
		if err != nil {
			return "", nil, "", err
		}
		totalBytes += len(img.Content)
		if totalBytes > VisualMaxPageImagesBytes {
			return "", nil, "", errno.VisualPayloadTooLarge.WithMessage(
				fmt.Sprintf("Visual card local images exceed %d byte page budget.", VisualMaxPageImagesBytes),
			)
		}
		dataURI := "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Content)
		hydrated[rawSrc] = dataURI
		_, _ = hasher.Write([]byte(rawSrc))
		_, _ = hasher.Write([]byte(img.Revision))
		b.WriteString(prefix + quote + dataURI + quote)
		lastEnd = m[1]
	}
	b.WriteString(html[lastEnd:])
	return b.String(), hydrated, hex.EncodeToString(hasher.Sum(nil)), nil
}

func isLocalImgSrc(src string) bool {
	lower := strings.ToLower(strings.TrimSpace(src))
	if lower == "" {
		return false
	}
	for _, prefix := range []string{"http://", "https://", "data:", "blob:", "//", "#"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

func readConfinedRegularFile(rootDir string, relParts []string, maxBytes int, entityLabel string) ([]byte, string, string, error) {
	if err := validateRelativeSegmentSlice(relParts); err != nil {
		return nil, "", "", err
	}
	if isLink, err := isSymlinkOrReparsePoint(rootDir); err == nil && isLink {
		return nil, "", "", errno.WorkbenchPathForbidden.WithMessage("Root directory must not be a symlink or NTFS junction.")
	}
	if err := walkCheckNoReparse(rootDir, relParts, entityLabel); err != nil {
		return nil, "", "", err
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("%s not found.", entityLabel))
		}
		return nil, "", "", fmt.Errorf("open os.Root %q: %w", rootDir, err)
	}
	defer func() { _ = root.Close() }()

	relSlash := strings.Join(relParts, "/")
	lfi, err := root.Lstat(relSlash)
	if err != nil {
		return nil, "", "", mapVisualRootErr(err, entityLabel, relSlash)
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return nil, "", "", errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Target %q is a symlink or non-regular file.", relSlash))
	}

	f, err := root.Open(relSlash)
	if err != nil {
		return nil, "", "", mapVisualRootErr(err, entityLabel, relSlash)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, "", "", fmt.Errorf("stat opened visual file %q: %w", relSlash, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, "", "", errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Target %q is not a regular file.", relSlash))
	}
	if fi.Size() > int64(maxBytes) {
		return nil, "", "", errno.VisualPayloadTooLarge.WithMessage(
			fmt.Sprintf("File exceeds %d byte safety limit (%d bytes).", maxBytes, fi.Size()),
		)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, "", "", fmt.Errorf("read visual file %q: %w", relSlash, err)
	}
	if len(data) > maxBytes {
		return nil, "", "", errno.VisualPayloadTooLarge.WithMessage(
			fmt.Sprintf("File exceeds %d byte safety limit.", maxBytes),
		)
	}
	sum := sha256.Sum256(data)
	resolved := filepath.Join(append([]string{rootDir}, relParts...)...)
	return data, hex.EncodeToString(sum[:]), resolved, nil
}

func walkCheckNoReparse(rootDir string, relParts []string, entityLabel string) error {
	cursor := rootDir
	lastIdx := len(relParts) - 1
	relFull := strings.Join(relParts, "/")
	for idx, seg := range relParts {
		cursor = filepath.Join(cursor, seg)
		if err := verifyPathComponent(cursor, strings.Join(relParts[:idx+1], "/"), relFull, entityLabel, idx == lastIdx); err != nil {
			return err
		}
	}
	return nil
}

func verifyPathComponent(fullPath, prefixRel, relFull, entityLabel string, isLeaf bool) error {
	isLink, err := isSymlinkOrReparsePoint(fullPath)
	if isLink {
		return errno.WorkbenchPathForbidden.WithMessage(
			fmt.Sprintf("Refused to follow symbolic link or NTFS junction at %q.", prefixRel),
		)
	}
	if err != nil {
		return mapComponentStatErr(err, fullPath, relFull, entityLabel)
	}
	fi, sErr := os.Lstat(fullPath)
	if sErr != nil {
		return mapComponentStatErr(sErr, fullPath, relFull, entityLabel)
	}
	if !isLeaf && !fi.IsDir() {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("%s %q not found.", entityLabel, relFull))
	}
	if isLeaf && !fi.Mode().IsRegular() {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Target %q is not a regular file.", relFull))
	}
	return nil
}

func mapComponentStatErr(err error, fullPath, relFull, entityLabel string) error {
	if errors.Is(err, os.ErrNotExist) {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("%s %q not found.", entityLabel, relFull))
	}
	if errors.Is(err, os.ErrPermission) {
		return errno.WorkbenchPathForbidden.WithMessage("Permission denied while inspecting confined path.")
	}
	return fmt.Errorf("lstat %q: %w", fullPath, err)
}

func mapVisualRootErr(err error, entityLabel, relSlash string) error {
	if errors.Is(err, os.ErrNotExist) {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("%s %q not found.", entityLabel, relSlash))
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "escapes from parent") || strings.Contains(msg, "symlink") || strings.Contains(msg, "too many levels") {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Path %q escapes root or traverses a symlink/junction.", relSlash)).WithCause(err)
	}
	if errors.Is(err, os.ErrPermission) {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Access denied for %q.", relSlash))
	}
	return fmt.Errorf("read confined visual %q: %w", relSlash, err)
}
