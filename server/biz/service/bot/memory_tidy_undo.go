package bot

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/LunaY77/ello/server/pkg/errno"
)

func (s *MemoryService) undoTidyFilesLocked(
	botID, snapRel string,
	scope UndoScope,
) (restoredTopics, deletedTopics []string, skipped []SkippedModifiedTopic, err error) {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, nil, nil, err
	}
	manifest, snapMemBytes, err := s.loadSnapshotArtifacts(snapRel)
	if err != nil {
		return nil, nil, nil, err
	}
	restoredTopics = []string{}
	deletedTopics = []string{}
	skipped = []SkippedModifiedTopic{}

	if scope == UndoScopeFull {
		memRel := rootRel + "/memory"
		if err := s.rollbackAddedTopics(memRel, manifest.Mutations.Added, &deletedTopics, &skipped); err != nil {
			return nil, nil, nil, err
		}
		if err := s.rollbackUpdatedTopics(memRel, snapRel, manifest.Mutations.Updated, &restoredTopics, &skipped); err != nil {
			return nil, nil, nil, err
		}
		if err := s.rollbackDeletedTopics(memRel, snapRel, manifest.Mutations.Deleted, &restoredTopics, &skipped); err != nil {
			return nil, nil, nil, err
		}
		if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
			return nil, nil, nil, err
		}
	}

	restoreBytes := snapMemBytes
	if !manifest.MemoryMD.Existed {
		restoreBytes = []byte(DefaultMemoryIndexContent)
	}
	if _, err := s.sandbox.writeFileAtomic(rootRel+"/"+MemoryIndexFilename, restoreBytes); err != nil {
		return nil, nil, nil, err
	}
	return restoredTopics, deletedTopics, skipped, nil
}

func (s *MemoryService) loadSnapshotArtifacts(snapRel string) (*tidySnapshotManifest, []byte, error) {
	manifestRaw, _, exists, err := s.sandbox.readRegularFile(snapRel + "/" + tidyManifestFilename)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Tidy snapshot manifest not found at %s.", snapRel))
	}
	var manifest tidySnapshotManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, nil, errno.TidySnapshotMissing.WithMessage("Tidy snapshot manifest is corrupted.").WithCause(err)
	}
	memBytes, _, memExists, err := s.sandbox.readRegularFile(snapRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, nil, err
	}
	if !memExists {
		return nil, nil, errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Tidy snapshot MEMORY.md not found at %s.", snapRel))
	}
	return &manifest, memBytes, nil
}

func (s *MemoryService) rollbackAddedTopics(
	memRel string,
	entries []tidyManifestAdded,
	deletedTopics *[]string,
	skipped *[]SkippedModifiedTopic,
) error {
	for _, entry := range entries {
		targetRel := memRel + "/" + entry.Topic + ".md"
		raw, _, exists, err := s.sandbox.readRegularFile(targetRel)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if ComputeTopicRevision(raw) == entry.AfterRev {
			if err := s.sandbox.removeRegularFile(targetRel); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			*deletedTopics = append(*deletedTopics, entry.URI)
		} else {
			*skipped = append(*skipped, SkippedModifiedTopic{
				URI:        entry.URI,
				Topic:      entry.Topic,
				ReasonCode: "modified_after_tidy",
			})
		}
	}
	return nil
}

func (s *MemoryService) rollbackUpdatedTopics(
	memRel, snapRel string,
	entries []tidyManifestUpdated,
	restoredTopics *[]string,
	skipped *[]SkippedModifiedTopic,
) error {
	for _, entry := range entries {
		targetRel := memRel + "/" + entry.Topic + ".md"
		raw, _, exists, err := s.sandbox.readRegularFile(targetRel)
		if err != nil {
			return err
		}
		if !exists || ComputeTopicRevision(raw) != entry.AfterRev {
			*skipped = append(*skipped, SkippedModifiedTopic{
				URI:        entry.URI,
				Topic:      entry.Topic,
				ReasonCode: "modified_after_tidy",
			})
			continue
		}
		snapRaw, _, snapExists, err := s.sandbox.readRegularFile(snapRel + "/" + entry.SnapshotFile)
		if err != nil {
			return err
		}
		if !snapExists {
			return errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
		}
		if _, err := s.sandbox.writeFileAtomic(targetRel, snapRaw); err != nil {
			return err
		}
		*restoredTopics = append(*restoredTopics, entry.URI)
	}
	return nil
}

func (s *MemoryService) rollbackDeletedTopics(
	memRel, snapRel string,
	entries []tidyManifestDeleted,
	restoredTopics *[]string,
	skipped *[]SkippedModifiedTopic,
) error {
	for _, entry := range entries {
		targetRel := memRel + "/" + entry.Topic + ".md"
		_, _, exists, err := s.sandbox.readRegularFile(targetRel)
		if err != nil {
			return err
		}
		if exists {
			*skipped = append(*skipped, SkippedModifiedTopic{
				URI:        entry.URI,
				Topic:      entry.Topic,
				ReasonCode: "recreated_after_tidy",
			})
			continue
		}
		snapRaw, _, snapExists, err := s.sandbox.readRegularFile(snapRel + "/" + entry.SnapshotFile)
		if err != nil {
			return err
		}
		if !snapExists {
			return errno.TidySnapshotMissing.WithMessage(fmt.Sprintf("Snapshot topic file missing: %s", entry.SnapshotFile))
		}
		if _, err := s.sandbox.writeFileAtomic(targetRel, snapRaw); err != nil {
			return err
		}
		*restoredTopics = append(*restoredTopics, entry.URI)
	}
	return nil
}
