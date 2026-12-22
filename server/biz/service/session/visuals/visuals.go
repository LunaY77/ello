// Package visuals enforces isolated, os.Root-confined reading of per-session
// HTML visual artifacts and local images referenced by visual cards.
//
// Security invariants:
//  1. Session scratch roots are computed solely via safefs.ScratchDirFor so
//     session visuals and workspacert workbench share one canonical SHA-256
//     directory layout immune to session-ID path traversal.
//  2. All file opens are bounded by Go 1.25 os.OpenRoot combined with explicit
//     safefs.IsSymlinkOrReparsePoint checks across every path segment (covering
//     POSIX symlinks and Windows NTFS Directory Junctions, including dangling
//     junctions) and safefs.RejectForbiddenRawSyntax (rejecting Windows extended
//     prefixes, UNC paths, drive-relative paths, NTFS ADS, trailing dots/spaces,
//     and Windows reserved device names).
//  3. Local `<img src>` hydration uses golang.org/x/net/html tokenization rather
//     than regular expressions so HTML attributes, quotes, comments, and script
//     blocks are handled safely without regex backtracking or attribute smuggling.
//  4. Image MIME types are sniffed strictly from magic bytes, never file extensions.
package visuals

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	xnethtml "golang.org/x/net/html"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Visual artifact safety limits aligned with the session visual scratch contract.
const (
	VisualMaxHTMLBytes       = 512 * 1024
	VisualMaxImageBytes      = 8 * 1024 * 1024
	VisualMaxPageImagesBytes = 16 * 1024 * 1024
	VisualMaxPageImagesCount = 32
	VisualMaxFilenameLen     = 180
)

// VisualResponse is returned by GET /v1/sessions/{sid}/visuals/{filename}.
type VisualResponse struct {
	Filename       string            `json:"filename"`
	HTML           string            `json:"html"`
	Revision       string            `json:"revision"`
	HasLocalImages bool              `json:"has_local_images"`
	LocalImages    map[string]string `json:"local_images"`
}

// SafeImageReadResult holds a verified, magic-byte-sniffed local visual image.
type SafeImageReadResult struct {
	Content      []byte
	MediaType    string
	Revision     string
	ResolvedPath string
}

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

// ScratchDirFor returns the canonical `<ello_home>/chat-scratch/<sha256(session_id)[:32]>`
// directory delegated directly to safefs.ScratchDirFor.
func (v *VisualScratchService) ScratchDirFor(sessionID string) (string, error) {
	dir := safefs.ScratchDirFor(v.elloHome, sessionID)
	if dir == "" {
		return "", errno.VisualInvalidRequest.WithMessage("Session ID must not be empty.")
	}
	return dir, nil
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

// DeleteScratchDir removes the isolated scratch directory for sessionID if it
// exists. It refuses to follow a symlink or NTFS junction at the scratch root.
func (v *VisualScratchService) DeleteScratchDir(sessionID string) error {
	if v == nil || strings.TrimSpace(v.elloHome) == "" {
		return nil
	}
	dir, err := v.ScratchDirFor(sessionID)
	if err != nil {
		return err
	}
	isLink, lErr := safefs.IsSymlinkOrReparsePoint(dir)
	if lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect scratch dir %q: %w", dir, lErr)
	}
	if isLink {
		return errno.WorkbenchPathForbidden.WithMessage("Refused to delete symlink or NTFS junction scratch directory.")
	}
	if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session scratch dir %q: %w", dir, err)
	}
	return nil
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
	if safefs.IsWindowsReservedDeviceName(raw) {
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

// hydrateLocalImages walks HTML tokens using golang.org/x/net/html and rewrites
// local `<img src="...">` attributes into base64 data URIs while preserving all
// non-img tokens verbatim (comments, scripts, styles, doctypes, formatting).
func hydrateLocalImages(doc string, allowedRoots []string) (string, map[string]string, string, error) {
	hydrated := make(map[string]string)
	totalBytes := 0
	hasher := sha256.New()

	tokenizer := xnethtml.NewTokenizer(strings.NewReader(doc))
	var out strings.Builder
	out.Grow(len(doc))

	for {
		tt := tokenizer.Next()
		if tt == xnethtml.ErrorToken {
			if errors.Is(tokenizer.Err(), io.EOF) {
				break
			}
			return "", nil, "", errno.VisualInvalidRequest.WithMessage("Malformed visual HTML document.")
		}
		if tt != xnethtml.StartTagToken && tt != xnethtml.SelfClosingTagToken {
			out.Write(tokenizer.Raw())
			continue
		}
		rawToken := append([]byte(nil), tokenizer.Raw()...)
		tok := tokenizer.Token()
		if !strings.EqualFold(tok.Data, "img") {
			out.Write(rawToken)
			continue
		}

		rewritten, err := rewriteImgToken(tok, allowedRoots, hydrated, &totalBytes, hasher)
		if err != nil {
			return "", nil, "", err
		}
		if !rewritten.changed {
			out.Write(rawToken)
			continue
		}
		out.WriteString(renderImgToken(rewritten.token, tt == xnethtml.SelfClosingTagToken))
	}

	if len(hydrated) == 0 {
		return doc, hydrated, "", nil
	}
	return out.String(), hydrated, hex.EncodeToString(hasher.Sum(nil)), nil
}

type rewrittenImg struct {
	token   xnethtml.Token
	changed bool
}

func rewriteImgToken(
	tok xnethtml.Token,
	allowedRoots []string,
	hydrated map[string]string,
	totalBytes *int,
	hasher io.Writer,
) (rewrittenImg, error) {
	changed := false
	for i := range tok.Attr {
		if !strings.EqualFold(tok.Attr[i].Key, "src") {
			continue
		}
		rawSrc := tok.Attr[i].Val
		if !isLocalImgSrc(rawSrc) {
			continue
		}
		if existing, ok := hydrated[rawSrc]; ok {
			tok.Attr[i].Val = existing
			changed = true
			continue
		}
		if len(hydrated) >= VisualMaxPageImagesCount {
			return rewrittenImg{}, errno.VisualPayloadTooLarge.WithMessage(
				fmt.Sprintf("Visual card exceeds maximum %d embedded local images.", VisualMaxPageImagesCount),
			)
		}
		img, err := readVisualImageFromRoots(rawSrc, allowedRoots, VisualMaxImageBytes)
		if err != nil {
			return rewrittenImg{}, err
		}
		*totalBytes += len(img.Content)
		if *totalBytes > VisualMaxPageImagesBytes {
			return rewrittenImg{}, errno.VisualPayloadTooLarge.WithMessage(
				fmt.Sprintf("Visual card local images exceed %d byte page budget.", VisualMaxPageImagesBytes),
			)
		}
		dataURI := "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Content)
		hydrated[rawSrc] = dataURI
		_, _ = hasher.Write([]byte(rawSrc))
		_, _ = hasher.Write([]byte(img.Revision))
		tok.Attr[i].Val = dataURI
		changed = true
	}
	return rewrittenImg{token: tok, changed: changed}, nil
}

func renderImgToken(tok xnethtml.Token, selfClosing bool) string {
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(tok.Data)
	for _, a := range tok.Attr {
		b.WriteByte(' ')
		if a.Namespace != "" {
			b.WriteString(a.Namespace)
			b.WriteByte(':')
		}
		b.WriteString(a.Key)
		b.WriteString(`="`)
		b.WriteString(stdhtml.EscapeString(a.Val))
		b.WriteByte('"')
	}
	if selfClosing {
		b.WriteString(" />")
	} else {
		b.WriteByte('>')
	}
	return b.String()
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

func resolveImageRootAndParts(rawRef string, allowedRoots []string) (string, []string, error) {
	cleaned := strings.TrimSpace(rawRef)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return "", nil, errno.VisualInvalidRequest.WithMessage("Image path must not be empty.")
	}
	if strings.HasPrefix(strings.ToLower(cleaned), "file://") {
		decoded, err := netguard.ValidateFileURI(cleaned)
		if err != nil {
			return "", nil, errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Unsafe or forbidden file:// URL: %q", rawRef)).WithCause(err)
		}
		cleaned = decoded
	}
	if err := assertSafeLocalRefSyntax(cleaned, rawRef); err != nil {
		return "", nil, err
	}

	realRoots := collectExistingRealRoots(allowedRoots)
	if len(realRoots) == 0 {
		return "", nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Visual image %q not found.", rawRef))
	}

	stripped := safefs.StripExtendedPrefix(cleaned)
	if isAbsoluteLocalPath(stripped) {
		return matchAbsolutePathUnderRoots(stripped, realRoots, rawRef)
	}
	relParts, err := splitAndValidateRelativeParts(stripped, rawRef)
	if err != nil {
		return "", nil, err
	}
	for _, rootDir := range realRoots {
		if relativeProbeExistsOrReparse(rootDir, relParts) {
			return rootDir, relParts, nil
		}
	}
	return realRoots[0], relParts, nil
}

func assertSafeLocalRefSyntax(cleaned, rawRef string) error {
	if err := safefs.RejectForbiddenRawSyntax(cleaned); err != nil {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Forbidden image path syntax: %q", rawRef)).WithCause(err)
	}
	if isWindowsRootRelative(cleaned) {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Windows root-relative image path is forbidden: %q", rawRef))
	}
	return nil
}

func matchAbsolutePathUnderRoots(stripped string, realRoots []string, rawRef string) (string, []string, error) {
	if hasParentTraversalSeg(stripped) {
		return "", nil, errno.WorkbenchPathForbidden.WithMessage("Absolute image path must not contain parent traversal segments.")
	}
	normAbs := filepath.Clean(stripped)
	if rootDir, parts, ok := findDirectRootMatch(normAbs, realRoots); ok {
		if err := validateRelativeSegmentSlice(parts); err != nil {
			return "", nil, err
		}
		return rootDir, parts, nil
	}
	if rootDir, parts, ok := findParentRealRootMatch(normAbs, realRoots); ok {
		return rootDir, parts, nil
	}
	return "", nil, errno.WorkbenchPathForbidden.WithMessage(
		fmt.Sprintf("Image path %q escapes authorized session scratch and workspace boundaries.", rawRef),
	)
}

func hasParentTraversalSeg(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func findDirectRootMatch(normAbs string, realRoots []string) (string, []string, bool) {
	for _, rootDir := range realRoots {
		if parts, ok := relativePartsUnderRoot(normAbs, rootDir); ok && len(parts) > 0 {
			return rootDir, parts, true
		}
	}
	return "", nil, false
}

func findParentRealRootMatch(normAbs string, realRoots []string) (string, []string, bool) {
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(normAbs))
	if err != nil {
		return "", nil, false
	}
	for _, rootDir := range realRoots {
		if pParts, ok := relativePartsUnderRoot(parentReal, rootDir); ok {
			parts := append(pParts, filepath.Base(normAbs))
			if len(parts) > 0 && validateRelativeSegmentSlice(parts) == nil {
				return rootDir, parts, true
			}
		}
	}
	return "", nil, false
}

func relativeProbeExistsOrReparse(rootDir string, relParts []string) bool {
	cursor := rootDir
	lastIdx := len(relParts) - 1
	for idx, seg := range relParts {
		cursor = filepath.Join(cursor, seg)
		isLink, err := safefs.IsSymlinkOrReparsePoint(cursor)
		if isLink {
			return true
		}
		if err != nil {
			return false
		}
		if idx == lastIdx {
			return true
		}
	}
	return false
}

func collectExistingRealRoots(allowedRoots []string) []string {
	out := make([]string, 0, len(allowedRoots))
	seen := make(map[string]struct{}, len(allowedRoots))
	for _, r := range allowedRoots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		realPath, err := filepath.EvalSymlinks(r)
		if err != nil {
			continue
		}
		fi, sErr := os.Stat(realPath)
		if sErr != nil || !fi.IsDir() {
			continue
		}
		clean := filepath.Clean(safefs.StripExtendedPrefix(realPath))
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			out = append(out, clean)
		}
	}
	return out
}

func splitAndValidateRelativeParts(raw, origRef string) ([]string, error) {
	slash := strings.ReplaceAll(raw, `\`, "/")
	rawSegs := strings.Split(slash, "/")
	parts := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return nil, errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Relative image path %q escapes root.", origRef))
		}
		parts = append(parts, seg)
	}
	if err := validateRelativeSegmentSlice(parts); err != nil {
		return nil, err
	}
	return parts, nil
}

func validateRelativeSegmentSlice(parts []string) error {
	if len(parts) == 0 {
		return errno.VisualInvalidRequest.WithMessage("Relative path must not be empty.")
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\:\x00") || safefs.HasUnsafeSegment(seg) {
			return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Unsafe path segment rejected: %q", seg))
		}
	}
	return nil
}

func relativePartsUnderRoot(candidate, rootDir string) ([]string, bool) {
	candNorm := filepath.Clean(safefs.StripExtendedPrefix(candidate))
	rootNorm := filepath.Clean(safefs.StripExtendedPrefix(rootDir))
	candCmp := candNorm
	rootCmp := rootNorm
	if runtime.GOOS == "windows" {
		candCmp = strings.ToLower(candNorm)
		rootCmp = strings.ToLower(rootNorm)
	}
	if candCmp == rootCmp {
		return []string{}, true
	}
	prefix := strings.TrimRight(rootCmp, string(filepath.Separator)) + string(filepath.Separator)
	if !strings.HasPrefix(candCmp, prefix) {
		return nil, false
	}
	rel := candNorm[len(strings.TrimRight(rootNorm, string(filepath.Separator)))+1:]
	slash := strings.ReplaceAll(rel, `\`, "/")
	rawParts := strings.Split(slash, "/")
	out := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return nil, false
		}
		out = append(out, p)
	}
	return out, true
}

func isWindowsRootRelative(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return (strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`)) && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, `\\`)
}

func isAbsoluteLocalPath(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func readConfinedRegularFile(rootDir string, relParts []string, maxBytes int, entityLabel string) ([]byte, string, string, error) {
	if err := validateRelativeSegmentSlice(relParts); err != nil {
		return nil, "", "", err
	}
	if isLink, err := safefs.IsSymlinkOrReparsePoint(rootDir); err == nil && isLink {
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
	isLink, err := safefs.IsSymlinkOrReparsePoint(fullPath)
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
