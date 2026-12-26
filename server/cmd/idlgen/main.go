// Command idlgen drives three-way code generation from top-level idl/:
//  1. CloudWeGo hz model + DI descriptor reflection -> server/biz/{model,router}
//  2. protoc-gen-openapi (idl/public/*.proto ONLY) -> docs/openapi.json
//  3. Protobuf descriptor reflection -> cli/internal/api/client_gen.go (pure stdlib)
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "idlgen error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}
	serverDir := filepath.Join(repoRoot, "server")
	idlDir := filepath.Join(repoRoot, "idl")
	thirdPartyDir := filepath.Join(idlDir, "third_party")

	publicProtos, err := globProtos(filepath.Join(idlDir, "public"))
	if err != nil {
		return err
	}
	internalProtos, err := globProtos(filepath.Join(idlDir, "internal"))
	if err != nil {
		return err
	}
	serviceProtos := make([]string, 0, len(publicProtos)+len(internalProtos))
	openAPIProtos := make([]string, 0, len(publicProtos))
	cliProtos := make([]string, 0, len(publicProtos)+len(internalProtos))
	seenBasenames := make(map[string]string, len(publicProtos)+len(internalProtos))
	for _, p := range publicProtos {
		base := filepath.Base(p)
		if prev, dup := seenBasenames[base]; dup {
			return fmt.Errorf("duplicate proto basename %q (%s and %s) would collide in protoregistry", base, prev, p)
		}
		seenBasenames[base] = p
		if base == "auth_options.proto" {
			continue
		}
		openAPIProtos = append(openAPIProtos, p)
		cliProtos = append(cliProtos, p)
		if base == "base.proto" {
			continue
		}
		serviceProtos = append(serviceProtos, p)
	}
	for _, p := range internalProtos {
		base := filepath.Base(p)
		if prev, dup := seenBasenames[base]; dup {
			return fmt.Errorf("duplicate proto basename %q (%s and %s) would collide in protoregistry", base, prev, p)
		}
		seenBasenames[base] = p
		cliProtos = append(cliProtos, p)
		serviceProtos = append(serviceProtos, p)
	}

	if err := runHzModels(serverDir, idlDir, thirdPartyDir, serviceProtos); err != nil {
		return err
	}
	if err := generateDIRouters(serverDir, idlDir, thirdPartyDir, serviceProtos); err != nil {
		return err
	}
	if err := generatePublicOpenAPI(repoRoot, idlDir, thirdPartyDir, openAPIProtos); err != nil {
		return err
	}
	if err := generateCLIClient(repoRoot, idlDir, thirdPartyDir, cliProtos); err != nil {
		return err
	}
	fmt.Println("idlgen completed successfully (server/biz, docs/openapi.json, cli/internal/schemadata/openapi.json.gz, cli/internal/api/client_gen.go)")
	return nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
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

func globProtos(dir string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.proto"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		return nil, fmt.Errorf("no .proto files found in %s", dir)
	}
	return matches, nil
}

func runHzModels(serverDir, idlDir, thirdPartyDir string, serviceProtos []string) error {
	relIDLDir, err := filepath.Rel(serverDir, idlDir)
	if err != nil {
		return err
	}
	relThirdParty, err := filepath.Rel(serverDir, thirdPartyDir)
	if err != nil {
		return err
	}
	for _, protoPath := range serviceProtos {
		relIDL, err := filepath.Rel(serverDir, protoPath)
		if err != nil {
			return err
		}
		if err := runHzModel(serverDir, filepath.ToSlash(relIDL), relIDLDir, relThirdParty); err != nil {
			return err
		}
	}
	return nil
}
