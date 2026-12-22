package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "archcheck FAILED:\n%v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("archcheck", flag.ContinueOnError)
	root := fs.String("root", ".", "Path to server module root directory")
	repoRootFlag := fs.String("repo-root", "", "Path to repository root containing go.work (auto-detected if empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absRoot, err := filepath.Abs(*root)
	if err != nil {
		return fmt.Errorf("resolve server root: %w", err)
	}
	repoRoot, err := resolveRepoRoot(absRoot, *repoRootFlag)
	if err != nil {
		return err
	}

	findings, err := Scan(absRoot)
	if err != nil {
		return err
	}
	isoFindings, err := ScanIsolation(repoRoot, absRoot)
	if err != nil {
		return err
	}
	findings = append(findings, isoFindings...)
	sortFindings(findings)

	if len(findings) > 0 {
		var sb strings.Builder
		for _, f := range findings {
			_, _ = fmt.Fprintf(&sb, "  - [%s] %s: %s\n", f.Rule, f.File, f.Detail)
		}
		return fmt.Errorf("%d architectural violation(s):\n%s", len(findings), sb.String())
	}

	_, _ = fmt.Fprintf(
		stdout,
		"archcheck PASSED: %d/%d DI handlers verified, 0 violations, OpenAPI/CLI/node isolation and zero-stub checks green.\n",
		len(diHandlerPkgs),
		len(diHandlerPkgs),
	)
	return nil
}

func resolveRepoRoot(serverRoot, explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("resolve repo root: %w", err)
		}
		return abs, nil
	}
	dir := serverRoot
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate repository root containing go.work")
		}
		dir = parent
	}
}

func sortFindings(findings []Finding) {
	slices.SortFunc(findings, func(a, b Finding) int {
		if c := strings.Compare(a.Rule, b.Rule); c != 0 {
			return c
		}
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return strings.Compare(a.Detail, b.Detail)
	})
}
