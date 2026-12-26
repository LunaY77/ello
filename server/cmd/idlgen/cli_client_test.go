package main

import (
	"bytes"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func buildFieldOptions(extStrings map[protowire.Number]string) *descriptorpb.FieldOptions {
	var raw []byte
	for num, val := range extStrings {
		raw = protowire.AppendTag(raw, num, protowire.BytesType)
		raw = protowire.AppendString(raw, val)
	}
	opts := &descriptorpb.FieldOptions{}
	opts.ProtoReflect().SetUnknown(raw)
	return opts
}

func TestReadStringExtHandlesAllWireTypesAndMalformedInput(t *testing.T) {
	if got := readStringExt(nil, extFieldBody); got != "" {
		t.Fatalf("readStringExt(nil) = %q, want empty", got)
	}

	// Build unknown fields mixing varint, fixed64, fixed32, unrelated bytes, and the target string extension.
	var raw []byte
	raw = protowire.AppendTag(raw, 1001, protowire.VarintType)
	raw = protowire.AppendVarint(raw, 42)
	raw = protowire.AppendTag(raw, 1002, protowire.Fixed64Type)
	raw = protowire.AppendFixed64(raw, 0x0102030405060708)
	raw = protowire.AppendTag(raw, 1003, protowire.Fixed32Type)
	raw = protowire.AppendFixed32(raw, 0x0a0b0c0d)
	raw = protowire.AppendTag(raw, 1004, protowire.BytesType)
	raw = protowire.AppendString(raw, "ignored")
	raw = protowire.AppendTag(raw, extFieldGoTag, protowire.BytesType)
	raw = protowire.AppendString(raw, `json:"count"`)

	opts := &descriptorpb.FieldOptions{}
	opts.ProtoReflect().SetUnknown(raw)

	if got := readStringExt(opts, extFieldGoTag); got != `json:"count"` {
		t.Fatalf("readStringExt(extFieldGoTag) = %q, want %q", got, `json:"count"`)
	}
	if got := readStringExt(opts, extFieldQuery); got != "" {
		t.Fatalf("readStringExt(absent) = %q, want empty", got)
	}
	// Matching field number with non-Bytes wire type returns empty safely.
	if got := readStringExt(opts, 1001); got != "" {
		t.Fatalf("readStringExt(varint field) = %q, want empty", got)
	}

	// Truncated wire bytes return empty without panicking.
	malformed := &descriptorpb.FieldOptions{}
	malformed.ProtoReflect().SetUnknown([]byte{0xff, 0xff})
	if got := readStringExt(malformed, extFieldGoTag); got != "" {
		t.Fatalf("readStringExt(malformed) = %q, want empty", got)
	}
}

func TestCLIClientCodegenOptionalScalarsExplicitTagsAndStruct(t *testing.T) {
	reqMsg := &descriptorpb.DescriptorProto{
		Name: proto.String("SampleRequest"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:    proto.String("item_id"),
				Number:  proto.Int32(1),
				Label:   descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:    descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
				Options: buildFieldOptions(map[protowire.Number]string{extFieldPath: "item_id"}),
			},
			{
				Name:           proto.String("enabled"),
				Number:         proto.Int32(2),
				Label:          descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:           descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				Proto3Optional: proto.Bool(true),
				Options:        buildFieldOptions(map[protowire.Number]string{extFieldBody: "enabled"}),
			},
			{
				Name:           proto.String("limit"),
				Number:         proto.Int32(3),
				Label:          descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:           descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
				Proto3Optional: proto.Bool(true),
				Options:        buildFieldOptions(map[protowire.Number]string{extFieldQuery: "limit"}),
			},
			{
				Name:     proto.String("payload"),
				Number:   proto.Int32(4),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String(".google.protobuf.Struct"),
				Options:  buildFieldOptions(map[protowire.Number]string{extFieldBody: "payload"}),
			},
		},
	}

	respMsg := &descriptorpb.DescriptorProto{
		Name: proto.String("SampleResponse"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:    proto.String("ok"),
				Number:  proto.Int32(1),
				Label:   descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:    descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				Options: buildFieldOptions(map[protowire.Number]string{extFieldGoTag: `json:"ok"`}),
			},
			{
				Name:    proto.String("count"),
				Number:  proto.Int32(2),
				Label:   descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:    descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
				Options: buildFieldOptions(map[protowire.Number]string{extFieldGoTag: `json:"count"`}),
			},
			{
				Name:    proto.String("items"),
				Number:  proto.Int32(3),
				Label:   descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
				Type:    descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
				Options: buildFieldOptions(map[protowire.Number]string{extFieldGoTag: `json:"items"`}),
			},
			{
				Name:           proto.String("approved"),
				Number:         proto.Int32(4),
				Label:          descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:           descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				Proto3Optional: proto.Bool(true),
			},
			{
				Name:     proto.String("meta"),
				Number:   proto.Int32(5),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String(".google.protobuf.Struct"),
			},
		},
	}

	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:        proto.String("public/sample.proto"),
				Package:     proto.String("ello.public.sample"),
				MessageType: []*descriptorpb.DescriptorProto{reqMsg, respMsg},
				Service: []*descriptorpb.ServiceDescriptorProto{
					{
						Name: proto.String("SampleService"),
						Method: []*descriptorpb.MethodDescriptorProto{
							{
								Name:       proto.String("UpdateSample"),
								InputType:  proto.String(".ello.public.sample.SampleRequest"),
								OutputType: proto.String(".ello.public.sample.SampleResponse"),
								Options:    buildMethodOptions(extMethodPost, "/v1/samples/:item_id", nil),
							},
						},
					},
				},
			},
		},
	}

	messages, methods, err := extractCLISchema(fds)
	if err != nil {
		t.Fatalf("extractCLISchema: %v", err)
	}
	first, err := renderCLIClientGo(messages, methods)
	if err != nil {
		t.Fatalf("renderCLIClientGo (1st): %v", err)
	}
	second, err := renderCLIClientGo(messages, methods)
	if err != nil {
		t.Fatalf("renderCLIClientGo (2nd): %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("renderCLIClientGo is not deterministic")
	}

	src := string(first)
	for _, want := range []string{
		"ItemId  string          `json:\"-\"`",
		"Enabled *bool           `json:\"enabled,omitempty\"`",
		"Limit   *int32          `json:\"-\"`",
		"Payload json.RawMessage `json:\"payload,omitempty\"`",
		"Ok       bool            `json:\"ok\"`",
		"Count    int32           `json:\"count\"`",
		"Items    []string        `json:\"items\"`",
		"Approved *bool           `json:\"approved,omitempty\"`",
		"Meta     json.RawMessage `json:\"meta,omitempty\"`",
		"func (m *SampleResponse) ensureNonNilSlices()",
		"resp.ensureNonNilSlices()",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("generated client_gen.go missing %q:\n%s", want, src)
		}
	}
}
