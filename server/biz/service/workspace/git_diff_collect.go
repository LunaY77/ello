package workspace

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
)

func buildDiffRefArgs(baseRef, targetRef *string) []string {
	if baseRef != nil && targetRef != nil {
		return []string{*baseRef, *targetRef}
	}
	if baseRef != nil {
		return []string{*baseRef}
	}
	return nil
}

func validateDiffRefArgs(diffRefs []string) ([]string, error) {
	safe := make([]string, 0, len(diffRefs))
	for _, ref := range diffRefs {
		cleaned, err := ValidateGitRefArg(ref, "diff_ref")
		if err != nil {
			return nil, err
		}
		safe = append(safe, cleaned)
	}
	return safe, nil
}

func (s *Service) collectTrackedDiffEntries(
	ctx context.Context,
	repoDir string,
	diffRefs []string,
	baseRef, targetRef *string,
	excludeTests bool,
	filterPath *string,
	wantHunks bool,
) ([]*wsmodel.DiffFileEntry, int, error) {
	safeRefs, err := validateDiffRefArgs(diffRefs)
	if err != nil {
		return nil, 0, err
	}
	numstatArgs := append([]string{"diff", "--numstat", "-z", "--end-of-options"}, safeRefs...)
	statusArgs := append([]string{"diff", "--name-status", "-z", "--end-of-options"}, safeRefs...)
	if filterPath != nil {
		numstatArgs = append(numstatArgs, "--", *filterPath)
		statusArgs = append(statusArgs, "--", *filterPath)
	} else {
		numstatArgs = append(numstatArgs, "--")
		statusArgs = append(statusArgs, "--")
	}
	numstatRes, err := s.git.RunGit(ctx, repoDir, numstatArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}
	statusRes, err := s.git.RunGit(ctx, repoDir, statusArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}

	numstats := parseNumstatZ(numstatRes.Stdout)
	statusMap := parseNameStatusZ(statusRes.Stdout)
	candidates, hunkPaths, excludedTests := s.buildTrackedCandidates(
		ctx, repoDir, numstats, statusMap, baseRef, targetRef, excludeTests, wantHunks,
	)

	if wantHunks && len(hunkPaths) > 0 {
		if err := s.attachTrackedHunks(ctx, repoDir, safeRefs, hunkPaths, candidates); err != nil {
			return nil, 0, err
		}
	}
	return candidates, excludedTests, nil
}

func (s *Service) buildTrackedCandidates(
	ctx context.Context,
	repoDir string,
	numstats []numstatItem,
	statusMap map[string]nameStatusItem,
	baseRef, targetRef *string,
	excludeTests, wantHunks bool,
) (candidates []*wsmodel.DiffFileEntry, hunkPaths []string, excludedTests int) {
	candidates = make([]*wsmodel.DiffFileEntry, 0, len(numstats))
	hunkPaths = make([]string, 0, len(numstats))
	for _, ns := range numstats {
		if excludeTests && IsTestFilePath(ns.path) {
			excludedTests++
			continue
		}
		st, oldP := resolveTrackedStatus(ns, statusMap)
		sizeBytes := s.probeDiffFileSize(ctx, repoDir, ns.path, st, baseRef, targetRef)
		truncated := sizeBytes != nil && *sizeBytes > MaxDiffFileBytes
		candidates = append(candidates, &wsmodel.DiffFileEntry{
			Path:      ns.path,
			OldPath:   oldP,
			Status:    st,
			Added:     ns.added,
			Deleted:   ns.deleted,
			IsBinary:  ns.isBinary,
			Truncated: truncated,
			SizeBytes: sizeBytes,
			Hunks:     make([]*wsmodel.DiffHunk, 0),
		})
		if wantHunks && !ns.isBinary && !truncated {
			hunkPaths = append(hunkPaths, ns.path)
		}
	}
	return candidates, hunkPaths, excludedTests
}

func resolveTrackedStatus(ns numstatItem, statusMap map[string]nameStatusItem) (string, *string) {
	st := "modified"
	oldP := ns.oldPath
	if mapped, ok := statusMap[ns.path]; ok {
		st = mapped.status
		if oldP == nil {
			oldP = mapped.oldPath
		}
	}
	return st, oldP
}

func (s *Service) attachTrackedHunks(
	ctx context.Context,
	repoDir string,
	diffRefs, hunkPaths []string,
	candidates []*wsmodel.DiffFileEntry,
) error {
	patchArgs := append([]string{"diff", "--unified=3", "--no-ext-diff", "--no-color", "--end-of-options"}, diffRefs...)
	patchArgs = append(patchArgs, "--")
	patchArgs = append(patchArgs, hunkPaths...)
	patchRes, err := s.git.RunGit(ctx, repoDir, patchArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return err
	}
	hunkMap := ParseUnifiedDiffHunks(patchRes.StdoutText())
	for _, entry := range candidates {
		if entry.IsBinary || entry.Truncated {
			continue
		}
		if parsed, ok := hunkMap[entry.Path]; ok {
			entry.Hunks = parsed.hunks
			entry.Truncated = entry.Truncated || parsed.truncated
		}
	}
	return nil
}

func (s *Service) probeDiffFileSize(
	ctx context.Context,
	repoDir, filePath, status string,
	baseRef, targetRef *string,
) *int64 {
	if status == "deleted" {
		if baseRef == nil || *baseRef == EmptyTreeSHA {
			return nil
		}
		return s.gitCatFileSize(ctx, repoDir, *baseRef+":"+filePath)
	}
	if targetRef != nil {
		return s.gitCatFileSize(ctx, repoDir, *targetRef+":"+filePath)
	}
	resolved, err := ResolveContainedPath(repoDir, filePath, "path")
	if err != nil {
		return nil
	}
	fi, statErr := os.Stat(resolved)
	if statErr != nil {
		return nil
	}
	sz := fi.Size()
	return &sz
}

func (s *Service) gitCatFileSize(ctx context.Context, repoDir, objectSpec string) *int64 {
	res, _ := s.git.RunGit(ctx, repoDir, []string{"cat-file", "-s", objectSpec}, nil, DefaultShortGitTimeout, false)
	if res.ReturnCode != 0 {
		return nil
	}
	val, err := strconv.ParseInt(strings.TrimSpace(res.StdoutText()), 10, 64)
	if err != nil {
		return nil
	}
	return &val
}

func (s *Service) collectUntrackedDiffEntries(
	ctx context.Context,
	repoDir string,
	excludeTests bool,
	filterPath *string,
	wantHunks bool,
) ([]*wsmodel.DiffFileEntry, int) {
	args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if filterPath != nil {
		args = append(args, "--", *filterPath)
	}
	lsRes, _ := s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, false)
	if lsRes.ReturnCode != 0 {
		return nil, 0
	}
	tokens := bytes.Split(lsRes.Stdout, []byte{0})
	entries := make([]*wsmodel.DiffFileEntry, 0, len(tokens))
	excluded := 0
	for _, tok := range tokens {
		if len(tok) == 0 {
			continue
		}
		rel := string(tok)
		if excludeTests && IsTestFilePath(rel) {
			excluded++
			continue
		}
		if entry := inspectUntrackedFile(repoDir, rel, wantHunks); entry != nil {
			entries = append(entries, entry)
		}
	}
	return entries, excluded
}

func inspectUntrackedFile(repoDir, relPath string, includeHunks bool) *wsmodel.DiffFileEntry {
	resolved, err := ResolveContainedPath(repoDir, relPath, "path")
	if err != nil {
		return nil
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	sz := fi.Size()
	f, err := os.Open(resolved)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	sample := make([]byte, binarySniffBytes)
	n, _ := f.Read(sample)
	if bytes.IndexByte(sample[:n], 0) >= 0 {
		return &wsmodel.DiffFileEntry{
			Path:      relPath,
			Status:    "untracked",
			IsBinary:  true,
			SizeBytes: &sz,
			Hunks:     make([]*wsmodel.DiffHunk, 0),
		}
	}
	if sz > MaxDiffFileBytes {
		return &wsmodel.DiffFileEntry{
			Path:      relPath,
			Status:    "untracked",
			Truncated: true,
			SizeBytes: &sz,
			Hunks:     make([]*wsmodel.DiffHunk, 0),
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxDiffFileBytes+1))
	if err != nil {
		return nil
	}
	lines := splitTextLines(string(raw))
	hunks := make([]*wsmodel.DiffHunk, 0, 1)
	if includeHunks && len(lines) > 0 {
		diffLines := make([]*wsmodel.DiffLine, len(lines))
		for i, text := range lines {
			ln := int32(i + 1)
			diffLines[i] = &wsmodel.DiffLine{Kind: "add", NewLine: &ln, Text: text}
		}
		hunks = append(hunks, &wsmodel.DiffHunk{
			Header:   fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines)),
			OldStart: 0,
			OldCount: 0,
			NewStart: 1,
			NewCount: int32(len(lines)),
			Lines:    diffLines,
		})
	}
	return &wsmodel.DiffFileEntry{
		Path:      relPath,
		Status:    "untracked",
		Added:     int32(len(lines)),
		SizeBytes: &sz,
		Hunks:     hunks,
	}
}

func splitTextLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return []string{""}
	}
	return strings.Split(normalized, "\n")
}
