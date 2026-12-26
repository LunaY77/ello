package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/cli/internal/skillsdata"
)

func TestVisibleReferencesHidesEmptyFilteredDocs(t *testing.T) {
	syntheticTopic := skillsdata.Topic{
		Name: "test",
		References: []skillsdata.Reference{
			{Name: "host-only", Path: "references/host-only.md", Content: "<!-- capability: host-admin -->\n# Secret Host\n<!-- /capability -->\n"},
			{Name: "common", Path: "references/common.md", Content: "# Common\nAlways shown.\n"},
		},
	}
	vis := visibleReferences(syntheticTopic, SkillCapabilities{HostAdmin: false, BotSession: true})
	if len(vis) != 1 || vis[0].Name != "common" {
		t.Fatalf("expected empty filtered reference hidden fail-closed, got %+v", vis)
	}
}

func TestMoveDirSafelyRejectsExistingDestination(t *testing.T) {
	srcCollision := filepath.Join(t.TempDir(), "src-skill")
	dstCollision := filepath.Join(t.TempDir(), "dst-skill")
	if err := os.MkdirAll(srcCollision, 0o755); err != nil {
		t.Fatalf("mkdir srcCollision: %v", err)
	}
	if err := os.MkdirAll(dstCollision, 0o755); err != nil {
		t.Fatalf("mkdir dstCollision: %v", err)
	}
	if err := moveDirSafely(srcCollision, dstCollision); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected moveDirSafely to reject existing destination, got: %v", err)
	}
}
