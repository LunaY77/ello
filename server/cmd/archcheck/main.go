package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	baselinePath := fs.String("baseline", "", "Path to archcheck-baseline.json (defaults to <root>/docs/archcheck-baseline.json)")
	writeBase := fs.Bool("write-baseline", false, "Regenerate baseline JSON from current Stage 2 legacy findings")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absRoot, err := filepath.Abs(*root)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	baseFile := *baselinePath
	if baseFile == "" {
		baseFile = filepath.Join(absRoot, "docs", "archcheck-baseline.json")
	}

	findings, err := Scan(absRoot)
	if err != nil {
		return err
	}

	if *writeBase {
		if err := WriteBaseline(baseFile, findings); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "archcheck wrote %d legacy ratchet entries to %s\n", len(findings), baseFile)
		return nil
	}

	baseline, err := LoadBaseline(baseFile)
	if err != nil {
		return err
	}

	errs := Evaluate(findings, baseline)
	if len(errs) > 0 {
		msg := ""
		for _, e := range errs {
			msg += "  - " + e + "\n"
		}
		return fmt.Errorf("%d architectural violation(s):\n%s", len(errs), msg)
	}

	_, _ = fmt.Fprintf(stdout, "archcheck PASSED: 0 new violations, 0 Stage 1 exemptions, %d legacy ratchet entries verified.\n", len(baseline.Entries))
	return nil
}
