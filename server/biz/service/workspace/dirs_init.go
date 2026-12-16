package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// GitInitOutcome captures the result of initializing a new local Git repository.
type GitInitOutcome struct {
	Path         string
	Name         string
	Branch       string
	CreatedFiles []string
}

// InitRepository creates a new directory under parentDir, runs git init, and
// optionally writes .gitignore and README.md inside an os.Root sandbox.
func (b *DirectoryBrowser) InitRepository(
	ctx context.Context,
	parentDir, name, defaultBranch string,
	createGitignore bool,
	gitignoreContent *string,
	createReadme bool,
	readmeContent *string,
) (*GitInitOutcome, error) {
	parentReal, err := b.NormalizeDirPath(parentDir)
	if err != nil {
		return nil, err
	}
	safeName, err := ValidateSingleName(name, "name")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	safeBranch, err := ValidateGitRefArg(defaultBranch, "default_branch")
	if err != nil {
		return nil, err
	}

	targetReal, err := b.prepareInitDir(parentReal, safeName)
	if err != nil {
		return nil, err
	}

	createdFiles, initErr := b.runGitInitAndSeed(
		ctx, targetReal, safeName, safeBranch,
		createGitignore, gitignoreContent, createReadme, readmeContent,
	)
	if initErr != nil {
		removeAllWithRetry(targetReal)
		return nil, initErr
	}
	return &GitInitOutcome{
		Path:         targetReal,
		Name:         safeName,
		Branch:       safeBranch,
		CreatedFiles: createdFiles,
	}, nil
}

func (b *DirectoryBrowser) prepareInitDir(parentReal, safeName string) (string, error) {
	targetJoined := filepath.Join(parentReal, safeName)
	if _, lErr := os.Lstat(targetJoined); lErr == nil {
		return "", errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Target directory already exists: %s", safeName),
		).WithDetails(map[string]string{"path": targetJoined})
	}
	targetReal, err := CanonicalizePath(targetJoined)
	if err != nil || !IsWithinRoots(targetReal, b.allowedRoots) {
		return "", errno.PathAccessDenied.WithMessage("Target directory is outside allowed browse roots.").
			WithDetails(map[string]string{"path": targetJoined})
	}
	if err := os.Mkdir(targetJoined, 0o755); err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	finalReal, err := CanonicalizePath(targetJoined)
	if err != nil || !IsWithinRoots(finalReal, b.allowedRoots) {
		removeAllWithRetry(targetJoined)
		return "", errno.PathAccessDenied.WithMessage("Target directory is outside allowed browse roots.").
			WithDetails(map[string]string{"path": targetJoined})
	}
	return finalReal, nil
}

func (b *DirectoryBrowser) runGitInitAndSeed(
	ctx context.Context,
	targetReal, safeName, safeBranch string,
	createGitignore bool,
	gitignoreContent *string,
	createReadme bool,
	readmeContent *string,
) ([]string, error) {
	res, err := b.git.RunGit(ctx, targetReal, []string{"init", "-b", safeBranch}, nil, DefaultGitTimeout, false)
	if err != nil {
		return nil, err
	}
	if res.ReturnCode != 0 {
		if _, err := b.git.RunGit(ctx, targetReal, []string{"init"}, nil, DefaultGitTimeout, true); err != nil {
			return nil, err
		}
		_, _ = b.git.RunGit(ctx, targetReal, []string{"symbolic-ref", "HEAD", "refs/heads/" + safeBranch}, nil, 15*time.Second, false)
	}
	return writeInitFilesSandboxed(targetReal, safeName, createGitignore, gitignoreContent, createReadme, readmeContent)
}

func writeInitFilesSandboxed(
	targetDir, name string,
	createGitignore bool,
	gitignoreContent *string,
	createReadme bool,
	readmeContent *string,
) ([]string, error) {
	created := make([]string, 0, 2)
	if !createGitignore && !createReadme {
		return created, nil
	}
	root, err := OpenDirRoot(targetDir)
	if err != nil {
		return nil, fmt.Errorf("open init target root: %w", err)
	}
	defer func() { _ = root.Close() }()

	if createGitignore {
		body := "__pycache__/\n.venv/\nnode_modules/\ndist/\nbuild/\n.env\n.DS_Store\n"
		if gitignoreContent != nil {
			body = *gitignoreContent
		}
		if err := writeFileInRoot(root, ".gitignore", body); err != nil {
			return nil, err
		}
		created = append(created, ".gitignore")
	}
	if createReadme {
		body := fmt.Sprintf("# %s\n", name)
		if readmeContent != nil {
			body = *readmeContent
		}
		if err := writeFileInRoot(root, "README.md", body); err != nil {
			return nil, err
		}
		created = append(created, "README.md")
	}
	return created, nil
}

func writeFileInRoot(root *os.Root, relPath, body string) error {
	f, err := root.Create(relPath)
	if err != nil {
		return fmt.Errorf("create %s: %w", relPath, err)
	}
	if _, err := io.WriteString(f, body); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", relPath, err)
	}
	return f.Close()
}
