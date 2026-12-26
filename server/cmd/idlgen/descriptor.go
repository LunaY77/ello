package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	extFieldQuery  = 50102
	extFieldHeader = 50103
	extFieldBody   = 50105
	extFieldPath   = 50106
	extFieldGoTag  = 51001

	extMethodGet       = 50201
	extMethodPost      = 50202
	extMethodPut       = 50203
	extMethodDelete    = 50204
	extMethodPatch     = 50205
	extMethodRouteAuth = 52001

	authOptionsProtoPackage = "ello.auth"
)

// protoRouteAuth holds the decoded (ello.auth.route_auth) MethodOption fields.
type protoRouteAuth struct {
	Roles         []string
	Scope         string
	Idempotent    bool
	StreamChannel string
	Public        bool
	DrainGuard    bool
	MaxBodyBytes  int64
	Present       bool
}

// isOptionOnlyProto reports whether f defines only protobuf custom options
// (such as idl/public/auth_options.proto) and must never emit OpenAPI schemas
// or CLI API DTOs.
func isOptionOnlyProto(f *descriptorpb.FileDescriptorProto) bool {
	return f != nil && f.GetPackage() == authOptionsProtoPackage
}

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
	if err := (proto.UnmarshalOptions{Resolver: &protoregistry.Types{}}).Unmarshal(raw, &fds); err != nil {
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

// extractMethodRouteAuth decodes the (ello.auth.route_auth) protobuf message
// extension (field 52001) directly from MethodOptions unknown fields so idlgen
// stays free of generated biz/model bootstrap cycles.
func extractMethodRouteAuth(opts *descriptorpb.MethodOptions) (protoRouteAuth, error) {
	if opts == nil {
		return protoRouteAuth{}, nil
	}
	raw := opts.ProtoReflect().GetUnknown()
	var out protoRouteAuth
	for len(raw) > 0 {
		num, wireType, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return protoRouteAuth{}, fmt.Errorf("malformed method option tag: %w", protowire.ParseError(tagLen))
		}
		raw = raw[tagLen:]
		valLen := protowire.ConsumeFieldValue(num, wireType, raw)
		if valLen < 0 {
			return protoRouteAuth{}, fmt.Errorf("malformed method option field %d: %w", num, protowire.ParseError(valLen))
		}
		fieldBytes := raw[:valLen]
		raw = raw[valLen:]
		if num != extMethodRouteAuth {
			continue
		}
		if wireType != protowire.BytesType {
			return protoRouteAuth{}, fmt.Errorf("option (ello.auth.route_auth) has unexpected wire type %d", wireType)
		}
		msgBytes, n := protowire.ConsumeBytes(fieldBytes)
		if n < 0 {
			return protoRouteAuth{}, fmt.Errorf("decode (ello.auth.route_auth) bytes: %w", protowire.ParseError(n))
		}
		out.Present = true
		if err := decodeRouteAuthMessage(msgBytes, &out); err != nil {
			return protoRouteAuth{}, err
		}
	}
	return out, nil
}

func decodeRouteAuthMessage(raw []byte, dst *protoRouteAuth) error {
	for len(raw) > 0 {
		num, wireType, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return fmt.Errorf("malformed RouteAuth field tag: %w", protowire.ParseError(tagLen))
		}
		raw = raw[tagLen:]
		switch num {
		case 1: // repeated string roles
			if wireType != protowire.BytesType {
				return fmt.Errorf("RouteAuth.roles has unexpected wire type %d", wireType)
			}
			s, n := protowire.ConsumeString(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.roles: %w", protowire.ParseError(n))
			}
			dst.Roles = append(dst.Roles, s)
			raw = raw[n:]
		case 2: // string scope
			if wireType != protowire.BytesType {
				return fmt.Errorf("RouteAuth.scope has unexpected wire type %d", wireType)
			}
			s, n := protowire.ConsumeString(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.scope: %w", protowire.ParseError(n))
			}
			dst.Scope = s
			raw = raw[n:]
		case 3: // bool idempotent
			if wireType != protowire.VarintType {
				return fmt.Errorf("RouteAuth.idempotent has unexpected wire type %d", wireType)
			}
			v, n := protowire.ConsumeVarint(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.idempotent: %w", protowire.ParseError(n))
			}
			dst.Idempotent = v != 0
			raw = raw[n:]
		case 4: // string stream_channel
			if wireType != protowire.BytesType {
				return fmt.Errorf("RouteAuth.stream_channel has unexpected wire type %d", wireType)
			}
			s, n := protowire.ConsumeString(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.stream_channel: %w", protowire.ParseError(n))
			}
			dst.StreamChannel = s
			raw = raw[n:]
		case 5: // bool public
			if wireType != protowire.VarintType {
				return fmt.Errorf("RouteAuth.public has unexpected wire type %d", wireType)
			}
			v, n := protowire.ConsumeVarint(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.public: %w", protowire.ParseError(n))
			}
			dst.Public = v != 0
			raw = raw[n:]
		case 6: // bool drain_guard
			if wireType != protowire.VarintType {
				return fmt.Errorf("RouteAuth.drain_guard has unexpected wire type %d", wireType)
			}
			v, n := protowire.ConsumeVarint(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.drain_guard: %w", protowire.ParseError(n))
			}
			dst.DrainGuard = v != 0
			raw = raw[n:]
		case 7: // int64 max_body_bytes
			if wireType != protowire.VarintType {
				return fmt.Errorf("RouteAuth.max_body_bytes has unexpected wire type %d", wireType)
			}
			v, n := protowire.ConsumeVarint(raw)
			if n < 0 {
				return fmt.Errorf("decode RouteAuth.max_body_bytes: %w", protowire.ParseError(n))
			}
			dst.MaxBodyBytes = int64(v)
			raw = raw[n:]
		default:
			return fmt.Errorf("unknown RouteAuth field number %d", num)
		}
	}
	return nil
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
