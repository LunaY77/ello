package workitem

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MaxAttachmentSizeBytes caps uploaded work-item comment attachments at 20 MiB.
const MaxAttachmentSizeBytes = 20 << 20

// AttachmentStore serves work-item attachments (including video .mp4 streams
// for mobile playback) strictly through Go 1.25 os.OpenRoot (backed by
// pkg/safefs) with RFC 9110 Range: bytes=start-end (200 / 206 / 416) support
// and zero symlink/NTFS-junction escape.
type AttachmentStore struct {
	sandbox *memory.RootSandbox
}

// NewAttachmentStore constructs an AttachmentStore rooted at baseDir.
func NewAttachmentStore(baseDir string) (*AttachmentStore, error) {
	sandbox, err := memory.NewRootSandbox(baseDir)
	if err != nil {
		return nil, err
	}
	return &AttachmentStore{sandbox: sandbox}, nil
}

// AttachmentRangeResult holds HTTP response metadata and a bounded streaming
// body for a single attachment Range request. Callers must always Close Body
// when non-nil.
type AttachmentRangeResult struct {
	StatusCode    int
	ContentType   string
	AcceptRanges  string
	ContentRange  string
	ETag          string
	TotalSize     int64
	Start         int64
	End           int64
	ContentLength int64
	Body          io.ReadCloser
}

// Close closes the underlying Body reader if present.
func (r *AttachmentRangeResult) Close() error {
	if r == nil || r.Body == nil {
		return nil
	}
	return r.Body.Close()
}

type boundedRootFileReader struct {
	root *os.Root
	file *os.File
	r    io.Reader
}

func (b *boundedRootFileReader) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// Close releases both the underlying file handle and its owning os.Root.
func (b *boundedRootFileReader) Close() error {
	var firstErr error
	if b.file != nil {
		if err := b.file.Close(); err != nil {
			firstErr = err
		}
	}
	if b.root != nil {
		if err := b.root.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ServeHTTPContent serves relPath directly onto a standard net/http response
// via http.ServeContent after verifying os.OpenRoot and symlink/junction safety.
func (s *AttachmentStore) ServeHTTPContent(w http.ResponseWriter, r *http.Request, relPath string) error {
	root, file, fi, err := s.sandbox.OpenRegularFileForRange(relPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
		_ = root.Close()
	}()
	w.Header().Set("Content-Type", detectAttachmentContentType(relPath))
	w.Header().Set("ETag", computeAttachmentETag(relPath, fi.Size(), fi.ModTime().UnixNano()))
	http.ServeContent(w, r, filepath.Base(relPath), fi.ModTime(), file)
	return nil
}

// OpenRange opens relPath inside the attachment os.Root sandbox and resolves an
// optional RFC 9110 Range header ("bytes=start-end", "bytes=start-", "bytes=-suffix").
//   - No Range header -> 200 OK streaming full file.
//   - Valid byte range -> 206 Partial Content with Content-Range: bytes start-end/total.
//   - Unsatisfiable or malformed Range -> 416 Range Not Satisfiable with Content-Range: bytes */total.
func (s *AttachmentStore) OpenRange(ctx context.Context, relPath, rangeHeader string) (*AttachmentRangeResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, file, fi, err := s.sandbox.OpenRegularFileForRange(relPath)
	if err != nil {
		return nil, err
	}

	totalSize := fi.Size()
	contentType := detectAttachmentContentType(relPath)
	etag := computeAttachmentETag(relPath, totalSize, fi.ModTime().UnixNano())

	trimmedRange := strings.TrimSpace(rangeHeader)
	if trimmedRange == "" {
		return &AttachmentRangeResult{
			StatusCode:    http.StatusOK,
			ContentType:   contentType,
			AcceptRanges:  "bytes",
			ETag:          etag,
			TotalSize:     totalSize,
			Start:         0,
			End:           max(int64(0), totalSize-1),
			ContentLength: totalSize,
			Body: &boundedRootFileReader{
				root: root,
				file: file,
				r:    file,
			},
		}, nil
	}

	start, end, ok := parseSingleByteRange(trimmedRange, totalSize)
	if !ok {
		_ = file.Close()
		_ = root.Close()
		return &AttachmentRangeResult{
			StatusCode:   http.StatusRequestedRangeNotSatisfiable,
			ContentType:  contentType,
			AcceptRanges: "bytes",
			ContentRange: fmt.Sprintf("bytes */%d", totalSize),
			ETag:         etag,
			TotalSize:    totalSize,
		}, nil
	}

	if _, err := file.Seek(start, io.SeekStart); err != nil {
		_ = file.Close()
		_ = root.Close()
		return nil, fmt.Errorf("seek attachment %q to %d: %w", relPath, start, err)
	}
	length := end - start + 1
	return &AttachmentRangeResult{
		StatusCode:    http.StatusPartialContent,
		ContentType:   contentType,
		AcceptRanges:  "bytes",
		ContentRange:  fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize),
		ETag:          etag,
		TotalSize:     totalSize,
		Start:         start,
		End:           end,
		ContentLength: length,
		Body: &boundedRootFileReader{
			root: root,
			file: file,
			r:    io.LimitReader(file, length),
		},
	}, nil
}

// parseRFC9110Digits parses a non-empty RFC 9110 1*DIGIT non-negative integer
// (strictly ASCII '0'..'9', rejecting leading '+' or '-' signs).
func parseRFC9110Digits(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// parseSingleByteRange parses RFC 9110 single byte-range specifications.
func parseSingleByteRange(header string, totalSize int64) (start, end int64, ok bool) {
	if totalSize <= 0 {
		return 0, 0, false
	}
	if len(header) < 6 || !strings.EqualFold(header[:6], "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(header[6:])
	if spec == "" || strings.ContainsRune(spec, ',') {
		return 0, 0, false
	}
	startStr, endStr, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	startStr = strings.TrimSpace(startStr)
	endStr = strings.TrimSpace(endStr)

	if startStr == "" {
		suffixLen, valid := parseRFC9110Digits(endStr)
		if !valid || suffixLen <= 0 {
			return 0, 0, false
		}
		if suffixLen >= totalSize {
			return 0, totalSize - 1, true
		}
		return totalSize - suffixLen, totalSize - 1, true
	}

	parsedStart, valid := parseRFC9110Digits(startStr)
	if !valid || parsedStart >= totalSize {
		return 0, 0, false
	}
	if endStr == "" {
		return parsedStart, totalSize - 1, true
	}
	parsedEnd, valid := parseRFC9110Digits(endStr)
	if !valid || parsedEnd < parsedStart {
		return 0, 0, false
	}
	if parsedEnd >= totalSize {
		parsedEnd = totalSize - 1
	}
	return parsedStart, parsedEnd, true
}

func detectAttachmentContentType(relPath string) string {
	ext := strings.ToLower(filepath.Ext(relPath))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".txt", ".log", ".md":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json"
	}
	if detected := mime.TypeByExtension(ext); detected != "" {
		return detected
	}
	return "application/octet-stream"
}

func computeAttachmentETag(relPath string, size, mtimeNano int64) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", relPath, size, mtimeNano)))
	return fmt.Sprintf(`"%s"`, hex.EncodeToString(h[:])[:16])
}

var unsafeActiveExts = map[string]struct{}{
	".svg":   {},
	".html":  {},
	".htm":   {},
	".xhtml": {},
	".xml":   {},
	".js":    {},
	".mjs":   {},
}

// safeRasterImageMIMEs lists the non-scriptable raster image MIME types
// permitted after verifying real file magic bytes via http.DetectContentType.
var safeRasterImageMIMEs = map[string]struct{}{
	"image/png":    {},
	"image/jpeg":   {},
	"image/gif":    {},
	"image/webp":   {},
	"image/bmp":    {},
	"image/x-icon": {},
}

func sanitizeUploadFilename(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	cleaned := strings.Trim(b.String(), ". _")
	if cleaned == "" {
		cleaned = "attachment.bin"
	}
	if len(cleaned) > 96 {
		ext := filepath.Ext(cleaned)
		if len(ext) > 16 {
			ext = ext[:16]
		}
		base := strings.TrimSuffix(cleaned, ext)
		if len(base) > 80 {
			base = base[:80]
		}
		cleaned = strings.Trim(base, ". _") + ext
	}
	return cleaned
}

func classifySafeUploadMIME(filename, declaredContentType string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if _, unsafeExt := unsafeActiveExts[ext]; unsafeExt {
		return "application/octet-stream"
	}
	detected := detectAttachmentContentType(filename)
	if detected == "application/octet-stream" && len(data) > 0 {
		sniffed, _, err := mime.ParseMediaType(http.DetectContentType(data))
		if err == nil && sniffed != "" {
			detected = sniffed
		}
	}
	if strings.TrimSpace(declaredContentType) != "" && detected == "application/octet-stream" {
		if parsed, _, err := mime.ParseMediaType(declaredContentType); err == nil && parsed != "" {
			detected = strings.ToLower(parsed)
		}
	}
	mediaBase := strings.ToLower(detected)
	if idx := strings.IndexByte(mediaBase, ';'); idx >= 0 {
		mediaBase = strings.TrimSpace(mediaBase[:idx])
	}
	if strings.Contains(mediaBase, "svg") ||
		strings.Contains(mediaBase, "html") ||
		strings.Contains(mediaBase, "javascript") ||
		strings.HasSuffix(mediaBase, "/xml") ||
		strings.HasSuffix(mediaBase, "+xml") {
		return "application/octet-stream"
	}
	// Any image/* classification (from extension, sniffing, or declared header)
	// must match real raster image magic bytes; spoofed .png/.jpg payloads are
	// downgraded to application/octet-stream.
	if strings.HasPrefix(mediaBase, "image/") {
		if len(data) == 0 {
			return "application/octet-stream"
		}
		sniffed, _, err := mime.ParseMediaType(http.DetectContentType(data))
		if err != nil {
			return "application/octet-stream"
		}
		sniffedBase := strings.ToLower(strings.TrimSpace(sniffed))
		if _, ok := safeRasterImageMIMEs[sniffedBase]; !ok {
			return "application/octet-stream"
		}
		return sniffedBase
	}
	return detected
}

// Save uploads and persists a bounded work item attachment inside the os.OpenRoot
// sandbox under <itemID>/<token>-<safeFilename>.
func (s *AttachmentStore) Save(
	ctx context.Context,
	itemID, rawFilename, contentType string,
	data []byte,
) (*AttachmentView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errno.ValidationError.WithMessage("Attachment file content must not be empty.")
	}
	if len(data) > MaxAttachmentSizeBytes {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Attachment exceeds maximum size of %d bytes.", MaxAttachmentSizeBytes),
		)
	}
	safeItemID, err := memory.ValidateSafeSegment(itemID, "item_id")
	if err != nil {
		return nil, err
	}
	cleanName := sanitizeUploadFilename(rawFilename)
	var tok [4]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return nil, fmt.Errorf("generate attachment prefix: %w", err)
	}
	storedName := hex.EncodeToString(tok[:]) + "-" + cleanName
	if _, err := memory.ValidateSafeSegment(storedName, "filename"); err != nil {
		return nil, err
	}
	if err := s.sandbox.EnsureDir(safeItemID); err != nil {
		return nil, err
	}
	relPath := safeItemID + "/" + storedName
	if _, err := s.sandbox.WriteFileAtomic(relPath, data); err != nil {
		return nil, err
	}
	effectiveCT := classifySafeUploadMIME(storedName, contentType, data)
	return &AttachmentView{
		ItemID:      safeItemID,
		Filename:    storedName,
		URI:         "/v1/items/" + safeItemID + "/attachments/" + storedName,
		ContentType: effectiveCT,
		SizeBytes:   int64(len(data)),
	}, nil
}

// ReadBase64 reads a sandboxed work item attachment and returns its metadata
// together with standard base64-encoded content for authenticated SPA previews.
func (s *AttachmentStore) ReadBase64(ctx context.Context, itemID, filename string) (*AttachmentView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	safeItemID, err := memory.ValidateSafeSegment(itemID, "item_id")
	if err != nil {
		return nil, err
	}
	safeFile, err := memory.ValidateSafeSegment(filename, "filename")
	if err != nil {
		return nil, err
	}
	relPath := safeItemID + "/" + safeFile
	data, _, exists, err := s.sandbox.ReadRegularFile(relPath)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Attachment %q was not found.", safeFile))
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	effectiveCT := classifySafeUploadMIME(safeFile, "", data)
	return &AttachmentView{
		ItemID:      safeItemID,
		Filename:    safeFile,
		URI:         "/v1/items/" + safeItemID + "/attachments/" + safeFile,
		ContentType: effectiveCT,
		SizeBytes:   int64(len(data)),
		DataBase64:  &encoded,
	}, nil
}
