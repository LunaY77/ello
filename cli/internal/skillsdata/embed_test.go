package skillsdata

import (
	"testing"
)

func TestLoadBundleAndDefensiveCopies(t *testing.T) {
	b1, err := Load()
	if err != nil {
		t.Fatalf("Load #1: %v", err)
	}
	if b1.SchemaVersion < 1 || len(b1.Topics) != 2 {
		t.Fatalf("unexpected bundle metadata: schema=%d topics=%d", b1.SchemaVersion, len(b1.Topics))
	}

	elloTopic, ok := b1.TopicByName("ello")
	if !ok {
		t.Fatal("missing 'ello' topic")
	}
	if len(elloTopic.References) != 6 {
		t.Fatalf("expected 6 references under ello, got %d", len(elloTopic.References))
	}
	if ref, found := elloTopic.ReferenceByName("terminal-and-open"); !found || ref.Path != "references/terminal-and-open.md" {
		t.Fatalf("ReferenceByName(terminal-and-open) = (%+v, %v)", ref, found)
	}
	if ref, found := elloTopic.ReferenceByName("references/terminal-and-open.md"); !found || ref.Name != "terminal-and-open" {
		t.Fatalf("ReferenceByName(references/terminal-and-open.md) = (%+v, %v)", ref, found)
	}
	if !b1.IsReleasedDigest("ello", elloTopic.StubSHA256) {
		t.Fatalf("current ello stub SHA-256 %s missing from released digests", elloTopic.StubSHA256)
	}

	// Mutating returned slice must not corrupt subsequent Load() calls.
	b1.Topics[0].Name = "mutated"
	b2, err := Load()
	if err != nil {
		t.Fatalf("Load #2: %v", err)
	}
	if b2.Topics[0].Name != "ello" {
		t.Fatalf("defensive copy broken: got %q", b2.Topics[0].Name)
	}
}
