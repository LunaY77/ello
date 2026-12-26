package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	extFieldQuery  = 50102
	extFieldHeader = 50103
	extFieldBody   = 50105
	extFieldPath   = 50106
	extFieldGoTag  = 51001

	extMethodGet    = 50201
	extMethodPost   = 50202
	extMethodPut    = 50203
	extMethodDelete = 50204
	extMethodPatch  = 50205
)

func loadFileDescriptorSet(idlDir, thirdPartyDir string, protos []string) (*descriptorpb.FileDescriptorSet, error) {
	tmpFile, err := os.CreateTemp("", "ello-fds-*.pb")
	if err != nil {
		return nil, err
	}
	fdsPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() {
		_ = os.Remove(fdsPath)
	}()

	args := []string{
		"-I", idlDir,
		"-I", thirdPartyDir,
		"--include_imports",
		"--include_source_info",
		"--descriptor_set_out=" + fdsPath,
	}
	for _, p := range protos {
		rel, err := filepath.Rel(idlDir, p)
		if err != nil {
			return nil, err
		}
		args = append(args, filepath.ToSlash(rel))
	}
	cmd := exec.Command("protoc", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("protoc descriptor_set_out failed: %w\n%s", err, string(out))
	}

	raw, err := os.ReadFile(fdsPath)
	if err != nil {
		return nil, err
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &fds); err != nil {
		return nil, err
	}
	return &fds, nil
}

func isNonBodyField(opts *descriptorpb.FieldOptions) bool {
	return readStringExt(opts, extFieldPath) != "" ||
		readStringExt(opts, extFieldQuery) != "" ||
		readStringExt(opts, extFieldHeader) != ""
}

func extractMethodRoute(opts *descriptorpb.MethodOptions) (string, string, bool) {
	if opts == nil {
		return "", "", false
	}
	checks := []struct {
		num    uint64
		method string
	}{
		{extMethodGet, "GET"},
		{extMethodPost, "POST"},
		{extMethodPut, "PUT"},
		{extMethodDelete, "DELETE"},
		{extMethodPatch, "PATCH"},
	}
	for _, c := range checks {
		if v := readStringExt(opts, c.num); v != "" {
			return c.method, v, true
		}
	}
	return "", "", false
}

// readStringExt decodes a proto2 length-delimited string extension from unknown
// fields without importing generated api.pb.go.
func readStringExt(msg proto.Message, fieldNum uint64) string {
	if msg == nil {
		return ""
	}
	raw := msg.ProtoReflect().GetUnknown()
	for len(raw) > 0 {
		num, wireType, rest, ok := consumeFieldHeader(raw)
		if !ok {
			return ""
		}
		val, next, ok := consumeFieldValue(wireType, rest)
		if !ok {
			return ""
		}
		if wireType == 2 && num == fieldNum {
			return string(val)
		}
		raw = next
	}
	return ""
}

func consumeFieldHeader(raw []byte) (uint64, uint64, []byte, bool) {
	tag, n := consumeVarint(raw)
	if n <= 0 {
		return 0, 0, nil, false
	}
	return tag >> 3, tag & 7, raw[n:], true
}

func consumeFieldValue(wireType uint64, raw []byte) ([]byte, []byte, bool) {
	switch wireType {
	case 0:
		_, m := consumeVarint(raw)
		if m <= 0 {
			return nil, nil, false
		}
		return nil, raw[m:], true
	case 1:
		if len(raw) < 8 {
			return nil, nil, false
		}
		return nil, raw[8:], true
	case 2:
		l, m := consumeVarint(raw)
		if m <= 0 || int(l) > len(raw[m:]) {
			return nil, nil, false
		}
		return raw[m : m+int(l)], raw[m+int(l):], true
	case 5:
		if len(raw) < 4 {
			return nil, nil, false
		}
		return nil, raw[4:], true
	default:
		return nil, nil, false
	}
}

func consumeVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func shortTypeName(full string) string {
	parts := strings.Split(full, ".")
	return parts[len(parts)-1]
}

func camelCase(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}
