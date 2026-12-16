package bot

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/LunaY77/ello/server/pkg/errno"
)

type topicFrontmatter struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description"`
	Type        MemoryType        `yaml:"type"`
	Maintenance MemoryMaintenance `yaml:"maintenance,omitempty"`
}

type parsedTopicFile struct {
	Name        string
	Description string
	Type        MemoryType
	Maintenance MemoryMaintenance
	Body        string
	Revision    string
	UpdatedAt   string
	RawBytes    []byte
}

func renderTopicMarkdown(draft TopicDraft) ([]byte, error) {
	if err := ValidateTopicName(draft.Name); err != nil {
		return nil, err
	}
	if _, ok := validMemoryTypes[draft.Type]; !ok {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid memory type %q.", draft.Type))
	}
	maint := draft.Maintenance
	if maint == "" {
		maint = MemoryMaintenanceAuto
	}
	if maint != MemoryMaintenanceAuto && maint != MemoryMaintenanceManual {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid memory maintenance %q.", maint))
	}
	fm := topicFrontmatter{
		Name:        draft.Name,
		Description: strings.TrimSpace(draft.Description),
		Type:        draft.Type,
	}
	if maint == MemoryMaintenanceManual {
		fm.Maintenance = MemoryMaintenanceManual
	}
	frontBytes, err := yaml.Marshal(fm)
	if err != nil {
		return nil, fmt.Errorf("marshal topic frontmatter: %w", err)
	}
	body := strings.TrimSpace(draft.Body)
	rendered := fmt.Sprintf("---\n%s---\n\n%s\n", string(frontBytes), body)
	return []byte(rendered), nil
}

func parseTopicMarkdown(expectedName string, raw []byte, updatedAt string) (*parsedTopicFile, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errno.MemoryInvalid.WithMessage("Topic file missing YAML frontmatter delimiter.")
	}
	rest := text[4:]
	endIdx := strings.Index(rest, "\n---\n")
	bodyStart := endIdx + 5
	if endIdx == -1 {
		if strings.HasSuffix(rest, "\n---") {
			endIdx = len(rest) - 4
			bodyStart = len(rest)
		} else {
			return nil, errno.MemoryInvalid.WithMessage("Topic file missing closing YAML frontmatter delimiter.")
		}
	}
	var fm topicFrontmatter
	if err := yaml.Unmarshal([]byte(rest[:endIdx]), &fm); err != nil {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid topic frontmatter YAML: %v", err))
	}
	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = expectedName
	}
	if err := ValidateTopicName(name); err != nil {
		return nil, err
	}
	if _, ok := validMemoryTypes[fm.Type]; !ok {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid memory type %q.", fm.Type))
	}
	maint := fm.Maintenance
	if maint == "" {
		maint = MemoryMaintenanceAuto
	}
	if maint != MemoryMaintenanceAuto && maint != MemoryMaintenanceManual {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid maintenance mode %q.", maint))
	}
	body := ""
	if bodyStart < len(rest) {
		body = strings.TrimSpace(rest[bodyStart:])
	}
	return &parsedTopicFile{
		Name:        name,
		Description: strings.TrimSpace(fm.Description),
		Type:        fm.Type,
		Maintenance: maint,
		Body:        body,
		Revision:    ComputeTopicRevision(raw),
		UpdatedAt:   updatedAt,
		RawBytes:    raw,
	}, nil
}

func renderMemoryIndex(topics []*parsedTopicFile) string {
	var b strings.Builder
	b.WriteString(strings.TrimSuffix(DefaultMemoryIndexContent, "\n"))
	b.WriteString("\n\n")
	for _, t := range topics {
		desc := strings.TrimSpace(t.Description)
		if desc == "" {
			fmt.Fprintf(&b, "- [%s](%s.md)\n", t.Name, t.Name)
		} else {
			fmt.Fprintf(&b, "- [%s](%s.md) — %s\n", t.Name, t.Name, desc)
		}
	}
	return b.String()
}

func listTopicsInSandboxDir(sandbox *rootSandbox, relMemDir string, includeManual bool) ([]*parsedTopicFile, []MemoryProblemItem, error) {
	entries, err := sandbox.listDirEntries(relMemDir)
	if err != nil {
		return nil, nil, err
	}
	var topics []*parsedTopicFile
	var problems []MemoryProblemItem
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".md") || name == MemoryIndexFilename {
			continue
		}
		topicSlug := strings.TrimSuffix(name, ".md")
		fileRel := relMemDir + "/" + name
		raw, updatedAt, exists, rErr := sandbox.readRegularFile(fileRel)
		if rErr != nil {
			if errors.Is(rErr, errno.SymlinkNotAllowed) {
				return nil, nil, rErr
			}
			problems = append(problems, MemoryProblemItem{File: name, Message: rErr.Error()})
			continue
		}
		if !exists {
			continue
		}
		parsed, pErr := parseTopicMarkdown(topicSlug, raw, updatedAt)
		if pErr != nil {
			problems = append(problems, MemoryProblemItem{
				File:     name,
				Message:  pErr.Error(),
				Revision: ComputeTopicRevision(raw),
			})
			continue
		}
		if !includeManual && parsed.Maintenance == MemoryMaintenanceManual {
			continue
		}
		topics = append(topics, parsed)
	}
	sort.Slice(topics, func(i, j int) bool {
		return topics[i].Name < topics[j].Name
	})
	sort.Slice(problems, func(i, j int) bool {
		return problems[i].File < problems[j].File
	})
	return topics, problems, nil
}

func readTopicInSandboxDir(sandbox *rootSandbox, relMemDir, topic string) (*parsedTopicFile, error) {
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	fileRel := relMemDir + "/" + topic + ".md"
	raw, updatedAt, exists, err := sandbox.readRegularFile(fileRel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	return parseTopicMarkdown(topic, raw, updatedAt)
}

func writeTopicInSandboxDir(
	sandbox *rootSandbox,
	relMemDir string,
	draft TopicDraft,
	expectedRev *string,
	autoTidy bool,
) (loaded *parsedTopicFile, operation string, err error) {
	if err := ValidateTopicName(draft.Name); err != nil {
		return nil, "", err
	}
	rendered, err := renderTopicMarkdown(draft)
	if err != nil {
		return nil, "", err
	}
	fileRel := relMemDir + "/" + draft.Name + ".md"
	existingRaw, _, exists, err := sandbox.readRegularFile(fileRel)
	if err != nil {
		return nil, "", err
	}
	if exists {
		currentRev := ComputeTopicRevision(existingRaw)
		if autoTidy {
			if existingParsed, pErr := parseTopicMarkdown(draft.Name, existingRaw, ""); pErr == nil &&
				existingParsed.Maintenance == MemoryMaintenanceManual {
				return nil, "", errno.MemoryConflict.WithMessage(
					fmt.Sprintf("Topic %q has maintenance: manual and cannot be modified by auto tidy.", draft.Name),
				)
			}
		}
		if expectedRev == nil || *expectedRev != currentRev {
			return nil, "", errno.MemoryConflict.WithMessage(
				fmt.Sprintf("Topic %q revision conflict (current=%s).", draft.Name, currentRev),
			)
		}
		operation = "updated"
	} else {
		if expectedRev != nil && *expectedRev != "" {
			return nil, "", errno.MemoryConflict.WithMessage(
				fmt.Sprintf("Topic %q does not exist, expected_revision must be omitted.", draft.Name),
			)
		}
		operation = "created"
	}

	updatedAt, err := sandbox.writeFileAtomic(fileRel, rendered)
	if err != nil {
		return nil, "", err
	}
	loaded, err = parseTopicMarkdown(draft.Name, rendered, updatedAt)
	if err != nil {
		return nil, "", err
	}
	return loaded, operation, nil
}

func deleteTopicInSandboxDir(
	sandbox *rootSandbox,
	relMemDir, topic, expectedRev string,
	autoTidy bool,
) error {
	if err := ValidateTopicName(topic); err != nil {
		return err
	}
	fileRel := relMemDir + "/" + topic + ".md"
	existingRaw, _, exists, err := sandbox.readRegularFile(fileRel)
	if err != nil {
		return err
	}
	if !exists {
		return errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	if autoTidy {
		if existingParsed, pErr := parseTopicMarkdown(topic, existingRaw, ""); pErr == nil &&
			existingParsed.Maintenance == MemoryMaintenanceManual {
			return errno.MemoryConflict.WithMessage(
				fmt.Sprintf("Topic %q has maintenance: manual and cannot be deleted by auto tidy.", topic),
			)
		}
	}
	currentRev := ComputeTopicRevision(existingRaw)
	if currentRev != expectedRev {
		return errno.MemoryConflict.WithMessage(
			fmt.Sprintf("Topic %q revision conflict (expected=%s, current=%s).", topic, expectedRev, currentRev),
		)
	}
	if err := sandbox.removeRegularFile(fileRel); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
		}
		return err
	}
	return nil
}

func rebuildIndexInSandboxDir(sandbox *rootSandbox, relMemDir string, relTopIndex string) ([]byte, error) {
	topics, _, err := listTopicsInSandboxDir(sandbox, relMemDir, true)
	if err != nil {
		return nil, err
	}
	rendered := []byte(renderMemoryIndex(topics))
	if _, err := sandbox.writeFileAtomic(relMemDir+"/"+MemoryIndexFilename, rendered); err != nil {
		return nil, err
	}
	if relTopIndex != "" {
		if _, err := sandbox.writeFileAtomic(relTopIndex, rendered); err != nil {
			return nil, err
		}
	}
	return rendered, nil
}

func countInferredFilesInSandbox(sandbox *rootSandbox, relInferredDir string) (int, error) {
	entries, err := sandbox.listDirEntries(relInferredDir)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			count++
		}
	}
	return count, nil
}

func paginateTopicItems(items []MemoryTopicItem, cursor string, limit int) (page []MemoryTopicItem, nextCursor *string, hasMore bool, err error) {
	clamped := clampPageLimit(limit, 50, 200)
	startIdx := 0
	if cursor != "" {
		parts, dErr := DecodeCursor(cursor, 1)
		if dErr != nil {
			return nil, nil, false, dErr
		}
		startIdx = len(items)
		for idx, it := range items {
			if it.Name == parts[0] {
				startIdx = idx + 1
				break
			}
		}
	}
	if startIdx >= len(items) {
		return []MemoryTopicItem{}, nil, false, nil
	}
	remaining := items[startIdx:]
	if len(remaining) > clamped {
		page = append([]MemoryTopicItem(nil), remaining[:clamped]...)
		enc := EncodeCursor(page[len(page)-1].Name)
		nextCursor = &enc
		return page, nextCursor, true, nil
	}
	return append([]MemoryTopicItem(nil), remaining...), nil, false, nil
}

// buildSimpleUnifiedDiff computes a compact unified diff between before and after
// MEMORY.md text without external dependencies.
func buildSimpleUnifiedDiff(beforeText, afterText string) string {
	if beforeText == afterText {
		return ""
	}
	beforeLines := splitLinesKeep(beforeText)
	afterLines := splitLinesKeep(afterText)
	var b strings.Builder
	b.WriteString("--- MEMORY.md (before)\n+++ MEMORY.md (after)\n")
	fmt.Fprintf(&b, "@@ -1,%d +1,%d @@\n", len(beforeLines), len(afterLines))
	beforeSet := make(map[string]int, len(beforeLines))
	for _, l := range beforeLines {
		beforeSet[l]++
	}
	afterSet := make(map[string]int, len(afterLines))
	for _, l := range afterLines {
		afterSet[l]++
	}
	for _, l := range beforeLines {
		if afterSet[l] > 0 {
			afterSet[l]--
			b.WriteString(" " + l)
		} else {
			b.WriteString("-" + l)
		}
	}
	for _, l := range afterLines {
		if beforeSet[l] > 0 {
			beforeSet[l]--
		} else {
			b.WriteString("+" + l)
		}
	}
	return b.String()
}

func splitLinesKeep(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.SplitAfter(s, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}
