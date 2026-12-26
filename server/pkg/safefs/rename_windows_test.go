//go:build windows

package safefs

import (
	"encoding/binary"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestBuildFileRenameInfoExBufferLayoutAndUnsupportedErrors(t *testing.T) {
	t.Parallel()

	const targetPath = `C:\Temp\models.json`
	utf16Path, err := windows.UTF16FromString(targetPath)
	if err != nil {
		t.Fatalf("UTF16FromString: %v", err)
	}
	const flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	buf, err := buildFileRenameInfoExBuffer(utf16Path, flags)
	if err != nil {
		t.Fatalf("buildFileRenameInfoExBuffer: %v", err)
	}

	var layout fileRenameInfoExLayout
	flagsOff := int(unsafe.Offsetof(layout.Flags))
	rootOff := int(unsafe.Offsetof(layout.RootDirectory))
	lenOff := int(unsafe.Offsetof(layout.FileNameLength))
	nameOff := int(unsafe.Offsetof(layout.FileName))

	if gotFlags := binary.LittleEndian.Uint32(buf[flagsOff : flagsOff+4]); gotFlags != flags {
		t.Fatalf("Flags = %#x, want %#x", gotFlags, flags)
	}
	for i := rootOff; i < rootOff+int(unsafe.Sizeof(layout.RootDirectory)); i++ {
		if buf[i] != 0 {
			t.Fatalf("RootDirectory byte[%d] = %d, want 0", i, buf[i])
		}
	}
	wantLenBytes := uint32((len(utf16Path) - 1) * 2)
	if gotLen := binary.LittleEndian.Uint32(buf[lenOff : lenOff+4]); gotLen != wantLenBytes {
		t.Fatalf("FileNameLength = %d, want %d", gotLen, wantLenBytes)
	}
	if len(buf) != nameOff+len(utf16Path)*2 {
		t.Fatalf("len(buf) = %d, want %d", len(buf), nameOff+len(utf16Path)*2)
	}
	decoded := make([]uint16, len(utf16Path))
	for i := range decoded {
		off := nameOff + i*2
		decoded[i] = binary.LittleEndian.Uint16(buf[off : off+2])
	}
	if gotPath := windows.UTF16ToString(decoded); gotPath != targetPath {
		t.Fatalf("decoded FileName = %q, want %q", gotPath, targetPath)
	}

	for _, unsupported := range []error{
		windows.ERROR_INVALID_PARAMETER,
		windows.ERROR_NOT_SUPPORTED,
		windows.ERROR_INVALID_FUNCTION,
	} {
		if !isRenameInfoExUnsupportedError(unsupported) {
			t.Errorf("isRenameInfoExUnsupportedError(%v) = false, want true", unsupported)
		}
	}
	for _, retryable := range []error{
		windows.ERROR_ACCESS_DENIED,
		windows.ERROR_SHARING_VIOLATION,
	} {
		if isRenameInfoExUnsupportedError(retryable) {
			t.Errorf("isRenameInfoExUnsupportedError(%v) = true, want false", retryable)
		}
		if !isTransientRenameError(retryable) {
			t.Errorf("isTransientRenameError(%v) = false, want true", retryable)
		}
	}
}
