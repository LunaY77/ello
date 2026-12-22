package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/LunaY77/ello/server/biz/dal"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// reconcileNestedBotStorage idempotently promotes any nested bot or project
// directories stored under `<dataDir>/bots/bots/<id>` or
// `<dataDir>/bots/projects/<id>` into the canonical `<dataDir>/bots/<id>` and
// `<dataDir>/projects/<id>` locations strictly inside Go 1.25 os.OpenRoot.
//
// Safety invariants:
//   - Symlinks and Windows NTFS Directory Junctions are rejected fail-closed
//     and never followed.
//   - When both source and canonical target already exist, neither directory is
//     overwritten or deleted; an explicit slog.Warn is emitted instead.
func reconcileNestedBotStorage(ctx context.Context, dataDir string, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	sb, err := safefs.Open(dataDir)
	if err != nil {
		return
	}
	defer func() { _ = sb.Close() }()

	reconcileNestedContainer(ctx, sb, "bots/bots", "bots", "bot_id", logger)
	reconcileNestedContainer(ctx, sb, "bots/projects", "projects", "project_id", logger)
}

func reconcileNestedContainer(
	ctx context.Context,
	sb *safefs.Sandbox,
	srcContainerRel string,
	dstParentRel string,
	segmentLabel string,
	logger *slog.Logger,
) {
	if _, srcContainerAbs, err := sb.Resolve(srcContainerRel, false); err != nil {
		return
	} else if isLink, lErr := safefs.IsSymlinkOrReparsePoint(srcContainerAbs); lErr != nil || isLink {
		logger.WarnContext(ctx, "skipping nested storage container that is a symlink or reparse point",
			"path", srcContainerRel)
		return
	}

	root := sb.OSRoot()
	lfi, err := root.Lstat(srcContainerRel)
	if err != nil {
		return
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.IsDir() {
		return
	}

	dirFile, err := root.Open(srcContainerRel)
	if err != nil {
		logger.WarnContext(ctx, "failed to open nested storage container", "path", srcContainerRel, "error", err)
		return
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		logger.WarnContext(ctx, "failed to list nested storage container", "path", srcContainerRel, "error", readErr)
		return
	}

	if mkErr := root.Mkdir(dstParentRel, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
		logger.WarnContext(ctx, "failed to create canonical parent directory", "path", dstParentRel, "error", mkErr)
		return
	}

	allMoved := true
	for _, entry := range entries {
		name := entry.Name()
		safeID, vErr := memory.ValidateSafeSegment(name, segmentLabel)
		if vErr != nil {
			logger.WarnContext(ctx, "skipping unsafe entry during nested storage reconciliation",
				"container", srcContainerRel, "entry", name)
			allMoved = false
			continue
		}
		srcRel := srcContainerRel + "/" + safeID
		dstRel := dstParentRel + "/" + safeID

		srcAbs := filepath.Join(sb.RootDir(), filepath.FromSlash(srcRel))
		if isLink, lErr := safefs.IsSymlinkOrReparsePoint(srcAbs); lErr != nil || isLink {
			logger.WarnContext(ctx, "skipping symlink or reparse point during nested storage reconciliation",
				"source", srcRel)
			allMoved = false
			continue
		}

		if _, statErr := root.Lstat(dstRel); statErr == nil {
			logger.WarnContext(ctx, "canonical directory already exists; preserving both directories without overwriting",
				"source", srcRel, "target", dstRel)
			allMoved = false
			continue
		} else if !errors.Is(statErr, os.ErrNotExist) {
			logger.WarnContext(ctx, "failed to inspect canonical target during storage reconciliation",
				"source", srcRel, "target", dstRel, "error", statErr)
			allMoved = false
			continue
		}

		if rnErr := root.Rename(srcRel, dstRel); rnErr != nil {
			logger.WarnContext(ctx, "failed to promote nested storage directory",
				"source", srcRel, "target", dstRel, "error", rnErr)
			allMoved = false
			continue
		}
		logger.InfoContext(ctx, "promoted nested storage directory to canonical path",
			"source", srcRel, "target", dstRel)
	}

	if allMoved {
		_ = root.Remove(srcContainerRel)
	}
}

// backfillBotHomeGuidance ensures every active (unarchived) Bot persisted in
// SQLite has its Bot home layout plus managed `AGENTS.md` and `CLAUDE.md`
// files on disk without ever overwriting existing `SOUL.md` or `MEMORY.md`.
func backfillBotHomeGuidance(ctx context.Context, pair *dal.DBPair, botSvc *botsvc.Service, logger *slog.Logger) {
	if pair == nil || botSvc == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	rows, err := pair.ReaderQuery.Bot.WithContext(ctx).
		Where(pair.ReaderQuery.Bot.ArchivedAt.IsNull()).
		Find()
	if err != nil {
		logger.WarnContext(ctx, "failed to load active bots for home guidance backfill", "error", err)
		return
	}
	for _, row := range rows {
		if err := botSvc.EnsureBotHome(ctx, row.ID, row.Name, row.Role); err != nil {
			logger.WarnContext(ctx, "failed to backfill bot home guidance files",
				"bot_id", row.ID, "name", row.Name, "error", err)
		}
	}
}
