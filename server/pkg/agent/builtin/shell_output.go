package builtin

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// headTailCapture is a streaming bounded io.Writer that retains at most
// headLimit leading bytes and tailLimit trailing bytes in memory, never
// allocating unbounded buffers regardless of child stdout/stderr volume.
type headTailCapture struct {
	headLimit  int
	tailLimit  int
	head       []byte
	tail       []byte
	tailWrite  int
	tailCount  int
	totalBytes int64
}

func newHeadTailCapture(headLimit, tailLimit int) *headTailCapture {
	if headLimit < 0 {
		headLimit = 0
	}
	if tailLimit < 0 {
		tailLimit = 0
	}
	return &headTailCapture{
		headLimit: headLimit,
		tailLimit: tailLimit,
	}
}

func (c *headTailCapture) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	c.totalBytes += int64(n)
	rest := p

	if len(c.head) < c.headLimit {
		need := min(c.headLimit-len(c.head), len(rest))
		c.head = append(c.head, rest[:need]...)
		rest = rest[need:]
	}
	if len(rest) == 0 || c.tailLimit == 0 {
		return n, nil
	}
	if c.tail == nil {
		c.tail = make([]byte, c.tailLimit)
	}
	if len(rest) >= c.tailLimit {
		copy(c.tail, rest[len(rest)-c.tailLimit:])
		c.tailWrite = 0
		c.tailCount = c.tailLimit
		return n, nil
	}
	first := min(len(rest), c.tailLimit-c.tailWrite)
	copy(c.tail[c.tailWrite:], rest[:first])
	if first < len(rest) {
		copy(c.tail[0:], rest[first:])
	}
	c.tailWrite = (c.tailWrite + len(rest)) % c.tailLimit
	c.tailCount = min(c.tailCount+len(rest), c.tailLimit)
	return n, nil
}

func (c *headTailCapture) orderedTail() []byte {
	if c.tailCount == 0 {
		return nil
	}
	out := make([]byte, c.tailCount)
	if c.tailCount < c.tailLimit {
		copy(out, c.tail[:c.tailCount])
		return out
	}
	first := copy(out, c.tail[c.tailWrite:])
	copy(out[first:], c.tail[:c.tailWrite])
	return out
}

func (c *headTailCapture) String() string {
	tail := c.orderedTail()
	if c.totalBytes <= int64(len(c.head)+len(tail)) {
		if len(tail) == 0 {
			return string(c.head)
		}
		combined := make([]byte, 0, len(c.head)+len(tail))
		combined = append(combined, c.head...)
		combined = append(combined, tail...)
		return string(combined)
	}
	headValid := trimRightIncompleteUTF8(c.head)
	tailValid := trimLeftIncompleteUTF8(tail)
	omitted := c.totalBytes - int64(len(headValid)) - int64(len(tailValid))
	if omitted < 0 {
		omitted = 0
	}
	return fmt.Sprintf("%s\n[... %d bytes omitted ...]\n%s", string(headValid), omitted, string(tailValid))
}

func truncateTailBytesUTF8(raw []byte, preDropped int64, limit int) string {
	if preDropped == 0 && len(raw) <= limit {
		return string(raw)
	}
	kept := raw
	omitted := preDropped
	if len(kept) > limit {
		omitted += int64(len(kept) - limit)
		kept = kept[len(kept)-limit:]
	}
	valid := trimLeftIncompleteUTF8(kept)
	omitted += int64(len(kept) - len(valid))
	if omitted <= 0 {
		return string(valid)
	}
	return fmt.Sprintf("[... %d leading bytes omitted ...]\n%s", omitted, string(valid))
}

// trimRightIncompleteUTF8 removes a trailing partial UTF-8 rune (up to 3 bytes)
// so truncating at an arbitrary byte offset never splits a multi-byte character.
func trimRightIncompleteUTF8(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	start := max(0, len(b)-4)
	for i := len(b) - 1; i >= start; i-- {
		if utf8.RuneStart(b[i]) {
			if utf8.FullRune(b[i:]) {
				return b
			}
			return b[:i]
		}
	}
	return b
}

// trimLeftIncompleteUTF8 skips leading UTF-8 continuation bytes left over after
// slicing from the tail of a byte stream.
func trimLeftIncompleteUTF8(b []byte) []byte {
	limit := min(len(b), 3)
	i := 0
	for i < limit && !utf8.RuneStart(b[i]) {
		i++
	}
	return b[i:]
}

func formatTimeoutOutput(timeout time.Duration, stdout, stderr string) string {
	parts := []string{fmt.Sprintf("Command timed out after %ds", int(timeout.Seconds()))}
	if s := strings.TrimSpace(stdout); s != "" {
		parts = append(parts, "[stdout before timeout]\n"+s)
	}
	if s := strings.TrimSpace(stderr); s != "" {
		parts = append(parts, "[stderr before timeout]\n"+s)
	}
	return strings.Join(parts, "\n")
}

func formatBashContent(stdout, stderr string, exitCode int) string {
	var sections []string
	if s := strings.TrimRight(stdout, "\r\n"); s != "" {
		sections = append(sections, s)
	}
	if s := strings.TrimRight(stderr, "\r\n"); s != "" {
		sections = append(sections, "[stderr]\n"+s)
	}
	if exitCode != 0 {
		sections = append(sections, fmt.Sprintf("[exit code: %d]", exitCode))
	}
	if len(sections) == 0 {
		return "(no output)"
	}
	return strings.Join(sections, "\n")
}
