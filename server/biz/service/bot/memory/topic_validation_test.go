package memory

import (
	"errors"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestValidateTopicNameIncludesSlugRulesAndUsageHint(t *testing.T) {
	t.Parallel()

	badTopics := []string{
		"中文主题",
		"bad space",
		"notes.md",
		"UpperCase",
		"-leading-dash",
		"memory",
		strings.Repeat("a", 65),
	}
	for _, topic := range badTopics {
		err := ValidateTopicName(topic)
		if !errors.Is(err, errno.ValidationError) {
			t.Fatalf("ValidateTopicName(%q) = %v, want MemoryInvalid", topic, err)
		}
		eno, ok := errno.AsError(err)
		if !ok {
			t.Fatalf("ValidateTopicName(%q): expected *errno.Error, got %T", topic, err)
		}
		for _, want := range []string{"[a-z0-9_-]", "1-64", ".md"} {
			if !strings.Contains(eno.Detail(), want) {
				t.Fatalf("ValidateTopicName(%q) detail missing %q: %q", topic, want, eno.Detail())
			}
		}
		hint := eno.Details()["usage_hint"]
		if !strings.Contains(hint, "[a-z0-9_-]") || !strings.Contains(hint, ".md") {
			t.Fatalf("ValidateTopicName(%q) details.usage_hint missing slug guidance: %+v", topic, eno.Details())
		}
	}

	for _, goodTopic := range []string{"a", "project_notes", "release-2026_12", strings.Repeat("a", 64)} {
		if err := ValidateTopicName(goodTopic); err != nil {
			t.Fatalf("ValidateTopicName(%q) unexpectedly failed: %v", goodTopic, err)
		}
	}
}
