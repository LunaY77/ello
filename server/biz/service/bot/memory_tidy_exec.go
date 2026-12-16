package bot

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

type tidySnapshotManifest struct {
	TidyRunID    string                       `json:"tidy_run_id"`
	BotID        string                       `json:"bot_id"`
	CreatedAt    string                       `json:"created_at"`
	MemoryMD     tidySnapshotMemoryMDMeta     `json:"memory_md"`
	TopicsBefore map[string]tidyTopicSnapMeta `json:"topics_before"`
	Mutations    tidyManifestMutations        `json:"mutations"`
}

type tidySnapshotMemoryMDMeta struct {
	Existed    bool   `json:"existed"`
	BeforeETag string `json:"before_etag"`
	AfterETag  string `json:"after_etag"`
}

type tidyTopicSnapMeta struct {
	URI          string            `json:"uri"`
	Revision     string            `json:"revision"`
	Maintenance  MemoryMaintenance `json:"maintenance"`
	SnapshotFile string            `json:"snapshot_file"`
}

type tidyManifestMutations struct {
	Added   []tidyManifestAdded   `json:"added"`
	Updated []tidyManifestUpdated `json:"updated"`
	Deleted []tidyManifestDeleted `json:"deleted"`
}

type tidyManifestAdded struct {
	Topic    string `json:"topic"`
	URI      string `json:"uri"`
	AfterRev string `json:"after_rev"`
}

type tidyManifestUpdated struct {
	Topic        string `json:"topic"`
	URI          string `json:"uri"`
	BeforeRev    string `json:"before_rev"`
	AfterRev     string `json:"after_rev"`
	SnapshotFile string `json:"snapshot_file"`
}

type tidyManifestDeleted struct {
	Topic        string `json:"topic"`
	URI          string `json:"uri"`
	BeforeRev    string `json:"before_rev"`
	SnapshotFile string `json:"snapshot_file"`
}

type preTidySnapshot struct {
	beforeBytes   []byte
	beforeExisted bool
	beforeText    string
	topicsBefore  map[string]tidyTopicSnapMeta
}

func (s *MemoryService) runTidyWithLockHeld(botID, tidyRunID string, plan TidyPlan) (TidyDiffSummary, int64, error) {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	snapRel, err := tidySnapshotRel(botID, tidyRunID)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}

	topicsBefore, _, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	snap, err := s.capturePreTidySnapshot(botID, rootRel, snapRel, topicsBefore)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}

	diffSummary, manifestMut, err := s.applyTidyMutations(botID, rootRel+"/memory", topicsBefore, plan)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	if err := s.writeInferredCandidatesFiles(rootRel+"/memory/inferred", plan.InferredCandidates); err != nil {
		return TidyDiffSummary{}, 0, err
	}

	topicsAfter, _, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	afterText := renderMemoryIndex(topicsAfter)
	if plan.MemoryMDOverride != nil {
		afterText = *plan.MemoryMDOverride
	}

	memChanged, memDiff, err := s.finalizeTidySnapshot(botID, rootRel, tidyRunID, snapRel, snap, manifestMut, afterText)
	if err != nil {
		return TidyDiffSummary{}, 0, err
	}
	diffSummary.MemoryMDDiff = memDiff
	topicChanges := int64(len(diffSummary.Adds) + len(diffSummary.Updates) + len(diffSummary.Deletes))
	changesCount := topicChanges
	if memChanged && topicChanges == 0 {
		changesCount = 1
	}
	return diffSummary, changesCount, nil
}

func (s *MemoryService) capturePreTidySnapshot(
	botID, rootRel, snapRel string,
	topics []*parsedTopicFile,
) (*preTidySnapshot, error) {
	if err := s.sandbox.ensureDir(snapRel + "/" + tidyTopicsDirname); err != nil {
		return nil, err
	}
	beforeBytes, _, existed, err := s.sandbox.readRegularFile(rootRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, err
	}
	if _, err := s.sandbox.writeFileAtomic(snapRel+"/"+MemoryIndexFilename, beforeBytes); err != nil {
		return nil, err
	}
	topicsBefore := make(map[string]tidyTopicSnapMeta, len(topics))
	for _, t := range topics {
		topicSnapRel := tidyTopicsDirname + "/" + t.Name + ".md"
		if _, err := s.sandbox.writeFileAtomic(snapRel+"/"+topicSnapRel, t.RawBytes); err != nil {
			return nil, err
		}
		topicsBefore[t.Name] = tidyTopicSnapMeta{
			URI:          MemoryURI(botID, t.Name),
			Revision:     t.Revision,
			Maintenance:  t.Maintenance,
			SnapshotFile: topicSnapRel,
		}
	}
	return &preTidySnapshot{
		beforeBytes:   beforeBytes,
		beforeExisted: existed,
		beforeText:    string(beforeBytes),
		topicsBefore:  topicsBefore,
	}, nil
}

func (s *MemoryService) applyTidyMutations(
	botID, memRel string,
	topicsBefore []*parsedTopicFile,
	plan TidyPlan,
) (TidyDiffSummary, tidyManifestMutations, error) {
	byName := make(map[string]*parsedTopicFile, len(topicsBefore))
	for _, t := range topicsBefore {
		byName[t.Name] = t
	}
	summary := TidyDiffSummary{
		Adds:    []string{},
		Updates: []TidyUpdateEntry{},
		Deletes: []string{},
		Skipped: []TidySkippedEntry{},
	}
	var mut tidyManifestMutations
	skippedSeen := make(map[string]struct{})
	skip := func(topicName, reasonCode string) {
		uri := MemoryURI(botID, topicName)
		key := uri + "|" + reasonCode
		if _, exists := skippedSeen[key]; exists {
			return
		}
		skippedSeen[key] = struct{}{}
		summary.Skipped = append(summary.Skipped, TidySkippedEntry{URI: uri, ReasonCode: reasonCode})
	}

	for _, t := range topicsBefore {
		if t.Maintenance == MemoryMaintenanceManual {
			skip(t.Name, "maintenance_manual")
		}
	}
	if err := s.applyTidyAdds(botID, memRel, byName, plan.Adds, &summary, &mut, skip); err != nil {
		return summary, mut, err
	}
	if err := s.applyTidyUpdates(botID, memRel, byName, plan.Updates, &summary, &mut, skip); err != nil {
		return summary, mut, err
	}
	if err := s.applyTidyDeletes(botID, memRel, byName, plan.Deletes, &summary, &mut, skip); err != nil {
		return summary, mut, err
	}
	return summary, mut, nil
}

func (s *MemoryService) applyTidyAdds(
	botID, memRel string,
	byName map[string]*parsedTopicFile,
	drafts []TopicDraft,
	summary *TidyDiffSummary,
	mut *tidyManifestMutations,
	skip func(string, string),
) error {
	for _, d := range drafts {
		if existing, ok := byName[d.Name]; ok {
			if existing.Maintenance == MemoryMaintenanceManual {
				skip(d.Name, "maintenance_manual")
			} else {
				skip(d.Name, "already_exists")
			}
			continue
		}
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, d, nil, true)
		if err != nil {
			if errors.Is(err, errno.MemoryConflict) {
				skip(d.Name, "conflict")
				continue
			}
			return err
		}
		uri := MemoryURI(botID, d.Name)
		summary.Adds = append(summary.Adds, uri)
		byName[d.Name] = loaded
		mut.Added = append(mut.Added, tidyManifestAdded{Topic: d.Name, URI: uri, AfterRev: loaded.Revision})
	}
	return nil
}

func (s *MemoryService) applyTidyUpdates(
	botID, memRel string,
	byName map[string]*parsedTopicFile,
	drafts []TopicDraft,
	summary *TidyDiffSummary,
	mut *tidyManifestMutations,
	skip func(string, string),
) error {
	for _, d := range drafts {
		existing, ok := byName[d.Name]
		if !ok {
			skip(d.Name, "not_found")
			continue
		}
		if existing.Maintenance == MemoryMaintenanceManual {
			skip(d.Name, "maintenance_manual")
			continue
		}
		beforeRev := existing.Revision
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, d, &beforeRev, true)
		if err != nil {
			if errors.Is(err, errno.MemoryConflict) {
				skip(d.Name, "concurrent_modification")
				continue
			}
			return err
		}
		if loaded.Revision == beforeRev {
			skip(d.Name, "unchanged")
			continue
		}
		uri := MemoryURI(botID, d.Name)
		summary.Updates = append(summary.Updates, TidyUpdateEntry{URI: uri, BeforeRev: beforeRev, AfterRev: loaded.Revision})
		byName[d.Name] = loaded
		mut.Updated = append(mut.Updated, tidyManifestUpdated{
			Topic:        d.Name,
			URI:          uri,
			BeforeRev:    beforeRev,
			AfterRev:     loaded.Revision,
			SnapshotFile: tidyTopicsDirname + "/" + d.Name + ".md",
		})
	}
	return nil
}

func (s *MemoryService) applyTidyDeletes(
	botID, memRel string,
	byName map[string]*parsedTopicFile,
	names []string,
	summary *TidyDiffSummary,
	mut *tidyManifestMutations,
	skip func(string, string),
) error {
	for _, name := range names {
		if err := ValidateTopicName(name); err != nil {
			return err
		}
		existing, ok := byName[name]
		if !ok {
			skip(name, "not_found")
			continue
		}
		if existing.Maintenance == MemoryMaintenanceManual {
			skip(name, "maintenance_manual")
			continue
		}
		beforeRev := existing.Revision
		if err := deleteTopicInSandboxDir(s.sandbox, memRel, name, beforeRev, true); err != nil {
			if errors.Is(err, errno.MemoryConflict) {
				skip(name, "concurrent_modification")
				continue
			}
			return err
		}
		uri := MemoryURI(botID, name)
		summary.Deletes = append(summary.Deletes, uri)
		delete(byName, name)
		mut.Deleted = append(mut.Deleted, tidyManifestDeleted{
			Topic:        name,
			URI:          uri,
			BeforeRev:    beforeRev,
			SnapshotFile: tidyTopicsDirname + "/" + name + ".md",
		})
	}
	return nil
}

func (s *MemoryService) writeInferredCandidatesFiles(inferredRel string, candidates []InferredMemoryCandidate) error {
	if len(candidates) == 0 {
		return nil
	}
	if err := s.sandbox.ensureDir(inferredRel); err != nil {
		return err
	}
	for _, c := range candidates {
		if err := ValidateTopicName(c.TopicName); err != nil {
			continue
		}
		raw, err := renderTopicMarkdown(TopicDraft{
			Name:        c.TopicName,
			Description: c.Description,
			Type:        MemoryTypeUser,
			Body:        c.Body,
		})
		if err != nil {
			return err
		}
		if _, err := s.sandbox.writeFileAtomic(inferredRel+"/"+c.TopicName+".md", raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *MemoryService) finalizeTidySnapshot(
	botID, rootRel, tidyRunID, snapRel string,
	snap *preTidySnapshot,
	mut tidyManifestMutations,
	afterText string,
) (bool, string, error) {
	afterBytes := []byte(afterText)
	changed := string(afterBytes) != string(snap.beforeBytes)
	if changed || !snap.beforeExisted {
		if _, err := s.sandbox.writeFileAtomic(rootRel+"/"+MemoryIndexFilename, afterBytes); err != nil {
			return false, "", err
		}
		if _, err := s.sandbox.writeFileAtomic(rootRel+"/memory/"+MemoryIndexFilename, afterBytes); err != nil {
			return false, "", err
		}
	}
	manifest := tidySnapshotManifest{
		TidyRunID: tidyRunID,
		BotID:     botID,
		CreatedAt: s.db.NowISO(),
		MemoryMD: tidySnapshotMemoryMDMeta{
			Existed:    snap.beforeExisted,
			BeforeETag: ComputeETag(snap.beforeBytes),
			AfterETag:  ComputeETag(afterBytes),
		},
		TopicsBefore: snap.topicsBefore,
		Mutations:    mut,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return false, "", fmt.Errorf("marshal tidy manifest: %w", err)
	}
	if _, err := s.sandbox.writeFileAtomic(snapRel+"/"+tidyManifestFilename, manifestBytes); err != nil {
		return false, "", err
	}
	s.pruneOldSnapshots(rootRel+"/snapshots", tidySnapshotDirPrefix+tidyRunID)
	return changed, buildSimpleUnifiedDiff(snap.beforeText, afterText), nil
}

func (s *MemoryService) pruneOldSnapshots(snapsDirRel, keepName string) {
	entries, err := s.sandbox.listDirEntries(snapsDirRel)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), tidySnapshotDirPrefix) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	if len(names) <= s.maxSnapshots {
		return
	}
	for _, stale := range names[s.maxSnapshots:] {
		if stale == keepName {
			continue
		}
		_ = s.sandbox.removeSubtree(snapsDirRel + "/" + stale)
	}
}
