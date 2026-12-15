package pty

import (
	"sync"
	"unicode/utf8"
)

// DefaultRingBufferBytes is the default 128KB terminal scrollback ring buffer size.
const DefaultRingBufferBytes = 128 * 1024

// ByteRingBuffer is a thread-safe bounded byte ring buffer that preserves the
// most recent terminal output bytes for lossless reconnect replay with UTF-8
// boundary alignment.
type ByteRingBuffer struct {
	mu           sync.Mutex
	maxBytes     int
	buf          []byte
	totalWritten int64
}

// NewByteRingBuffer constructs a ByteRingBuffer with capacity maxBytes.
func NewByteRingBuffer(maxBytes int) *ByteRingBuffer {
	if maxBytes <= 0 {
		maxBytes = DefaultRingBufferBytes
	}
	return &ByteRingBuffer{
		maxBytes: maxBytes,
		buf:      make([]byte, 0, min(maxBytes, 8192)),
	}
}

// Append writes data into the ring buffer, evicting oldest bytes when capacity
// is exceeded.
func (r *ByteRingBuffer) Append(data []byte) {
	if len(data) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.totalWritten += int64(len(data))
	if len(data) >= r.maxBytes {
		tail := data[len(data)-r.maxBytes:]
		r.buf = append(r.buf[:0], tail...)
		return
	}
	r.buf = append(r.buf, data...)
	if len(r.buf) > r.maxBytes {
		excess := len(r.buf) - r.maxBytes
		copy(r.buf, r.buf[excess:])
		r.buf = r.buf[:r.maxBytes]
	}
}

// Snapshot returns a copy of buffered bytes. When alignUTF8 is true and the
// buffer has previously wrapped, up to 3 orphaned UTF-8 continuation bytes at
// the start of the snapshot are trimmed so replay begins on a valid rune.
func (r *ByteRingBuffer) Snapshot(alignUTF8 bool) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.buf) == 0 {
		return nil
	}
	out := make([]byte, len(r.buf))
	copy(out, r.buf)
	if alignUTF8 && r.totalWritten > int64(r.maxBytes) {
		return trimLeadingUTF8Continuations(out)
	}
	return out
}

// Size returns the number of currently retained bytes.
func (r *ByteRingBuffer) Size() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.buf)
}

// TotalWritten returns the cumulative number of bytes appended over the buffer's lifetime.
func (r *ByteRingBuffer) TotalWritten() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.totalWritten
}

// Truncated reports whether oldest bytes have been evicted due to capacity overflow.
func (r *ByteRingBuffer) Truncated() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.totalWritten > int64(r.maxBytes)
}

// Clear resets retained bytes without clearing cumulative write counters.
func (r *ByteRingBuffer) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = r.buf[:0]
}

func trimLeadingUTF8Continuations(data []byte) []byte {
	skip := 0
	limit := min(3, len(data))
	for skip < limit && data[skip] >= 0x80 && data[skip] <= 0xBF {
		skip++
	}
	if skip == 0 {
		return data
	}
	return data[skip:]
}

// utf8ChunkDecoder incrementally reassembles split multi-byte UTF-8 sequences
// across successive Write calls while replacing invalid sequences with U+FFFD.
// Callers must serialize access (for example via Session.writeMu).
type utf8ChunkDecoder struct {
	pending []byte
}

// Decode appends p to any pending trailing bytes and returns only complete,
// valid UTF-8 bytes ready to forward to the PTY. Trailing incomplete multi-byte
// prefixes (1..3 bytes) are retained until the next Write call.
func (d *utf8ChunkDecoder) Decode(p []byte) []byte {
	if len(p) == 0 {
		return nil
	}
	combined := p
	if len(d.pending) > 0 {
		combined = make([]byte, 0, len(d.pending)+len(p))
		combined = append(combined, d.pending...)
		combined = append(combined, p...)
		d.pending = d.pending[:0]
	}

	out := make([]byte, 0, len(combined))
	i := 0
	for i < len(combined) {
		if combined[i] < utf8.RuneSelf {
			out = append(out, combined[i])
			i++
			continue
		}
		if !utf8.FullRune(combined[i:]) {
			d.pending = append(d.pending[:0], combined[i:]...)
			break
		}
		r, size := utf8.DecodeRune(combined[i:])
		if r == utf8.RuneError && size == 1 {
			out = utf8.AppendRune(out, utf8.RuneError)
			i++
			continue
		}
		out = append(out, combined[i:i+size]...)
		i += size
	}
	return out
}

// Flush drains any incomplete trailing bytes as U+FFFD replacement runes.
func (d *utf8ChunkDecoder) Flush() []byte {
	if len(d.pending) == 0 {
		return nil
	}
	d.pending = d.pending[:0]
	return utf8.AppendRune(nil, utf8.RuneError)
}
