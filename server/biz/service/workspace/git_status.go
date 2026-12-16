package workspace

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
)

// GetStatus executes `git status --porcelain=v2 --branch -z -uall` and returns
// structured staged, unstaged, untracked, and conflicted entries.
func (s *Service) GetStatus(ctx context.Context, worktreeID string, repoPath *string) (*wsmodel.GitStatusResult, error) {
	repoDir, normRel, _, err := s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	res, err := s.git.RunGit(ctx, repoDir, []string{"status", "--porcelain=v2", "--branch", "-z", "-uall"}, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, err
	}
	return ParsePorcelainV2Z(res.Stdout, worktreeID, normRel), nil
}

// ParsePorcelainV2Z parses NUL-delimited `git status --porcelain=v2 --branch -z` output.
func ParsePorcelainV2Z(raw []byte, worktreeID, repoPath string) *wsmodel.GitStatusResult {
	tokens := bytes.Split(raw, []byte{0})
	out := &wsmodel.GitStatusResult{
		WorktreeId: worktreeID,
		RepoPath:   repoPath,
		Staged:     make([]*wsmodel.GitStatusEntry, 0),
		Unstaged:   make([]*wsmodel.GitStatusEntry, 0),
		Untracked:  make([]string, 0),
		Conflicted: make([]*wsmodel.GitStatusEntry, 0),
	}
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		idx++
		if len(tok) == 0 {
			continue
		}
		line := string(tok)
		if strings.HasPrefix(line, "# ") {
			applyBranchHeader(line, out)
			continue
		}
		idx = handlePorcelainV2Entry(line, tokens, idx, out)
	}
	out.IsClean = len(out.Staged) == 0 && len(out.Unstaged) == 0 && len(out.Untracked) == 0 && len(out.Conflicted) == 0
	return out
}

func applyBranchHeader(line string, out *wsmodel.GitStatusResult) {
	switch {
	case strings.HasPrefix(line, "# branch.oid "):
		val := strings.TrimSpace(strings.TrimPrefix(line, "# branch.oid "))
		if val != "(initial)" && val != "" {
			out.HeadOid = &val
		}
	case strings.HasPrefix(line, "# branch.head "):
		val := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
		if val != "(detached)" {
			out.Branch = val
		}
	case strings.HasPrefix(line, "# branch.upstream "):
		val := strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		if val != "" {
			out.Upstream = &val
		}
	case strings.HasPrefix(line, "# branch.ab "):
		fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
		if len(fields) >= 2 {
			if a, err := strconv.Atoi(fields[0]); err == nil {
				out.Ahead = int32(absInt(a))
			}
			if b, err := strconv.Atoi(fields[1]); err == nil {
				out.Behind = int32(absInt(b))
			}
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func handlePorcelainV2Entry(line string, tokens [][]byte, idx int, out *wsmodel.GitStatusResult) int {
	switch {
	case strings.HasPrefix(line, "? "):
		out.Untracked = append(out.Untracked, line[2:])
	case strings.HasPrefix(line, "1 "):
		parts := strings.SplitN(line, " ", 9)
		if len(parts) >= 9 {
			appendXYEntry(parts[1], parts[8], nil, out)
		}
	case strings.HasPrefix(line, "2 "):
		parts := strings.SplitN(line, " ", 10)
		var origPath *string
		if idx < len(tokens) {
			p := string(tokens[idx])
			origPath = &p
		}
		idx++
		if len(parts) >= 10 {
			appendXYEntry(parts[1], parts[9], origPath, out)
		}
	case strings.HasPrefix(line, "u "):
		parts := strings.SplitN(line, " ", 11)
		if len(parts) >= 11 {
			xy := parts[1]
			xCode, yCode := splitXY(xy)
			out.Conflicted = append(out.Conflicted, &wsmodel.GitStatusEntry{
				Path:         parts[10],
				Status:       "unmerged",
				IndexCode:    xCode,
				WorktreeCode: yCode,
			})
		}
	}
	return idx
}

func splitXY(xy string) (string, string) {
	x, y := ".", "."
	if len(xy) >= 1 {
		x = xy[:1]
	}
	if len(xy) >= 2 {
		y = xy[1:2]
	}
	return x, y
}

func appendXYEntry(xy, path string, origPath *string, out *wsmodel.GitStatusResult) {
	xCode, yCode := splitXY(xy)
	if xCode != "." {
		out.Staged = append(out.Staged, &wsmodel.GitStatusEntry{
			Path:         path,
			OrigPath:     origPath,
			Status:       mapGitStatusChar(xCode),
			IndexCode:    xCode,
			WorktreeCode: yCode,
		})
	}
	if yCode != "." {
		out.Unstaged = append(out.Unstaged, &wsmodel.GitStatusEntry{
			Path:         path,
			OrigPath:     origPath,
			Status:       mapGitStatusChar(yCode),
			IndexCode:    xCode,
			WorktreeCode: yCode,
		})
	}
}

func mapGitStatusChar(code string) string {
	switch code {
	case "A":
		return "added"
	case "M":
		return "modified"
	case "D":
		return "deleted"
	case "R":
		return "renamed"
	case "C":
		return "copied"
	case "T":
		return "typechanged"
	case "U":
		return "unmerged"
	default:
		return "modified"
	}
}
