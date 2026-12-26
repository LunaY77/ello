package main

import (
	"bytes"
	"go/ast"
	"go/token"
	"strings"
)

func isGeneratedPath(rel string) bool {
	return strings.HasPrefix(rel, "biz/model/") ||
		strings.HasPrefix(rel, "biz/dal/query/") ||
		strings.HasSuffix(rel, "_gen.go") ||
		strings.HasSuffix(rel, ".pb.go")
}

// hasGeneratedHeader reports whether raw carries a standard Go generated-file
// header (`^// Code generated .* DO NOT EDIT\.$`) before the package clause.
func hasGeneratedHeader(raw []byte) bool {
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		trimmed := strings.TrimRight(string(line), "\r")
		if generatedHeaderPattern.MatchString(trimmed) {
			return true
		}
		if strings.HasPrefix(strings.TrimSpace(trimmed), "package ") {
			return false
		}
	}
	return false
}

func countLines(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	n := bytes.Count(raw, []byte{'\n'})
	if raw[len(raw)-1] != '\n' {
		n++
	}
	return n
}

// countFakeModelAnchors detects blank-identifier model anchor tricks in
// biz/handler/** (including pointer vars, value-only vars, untyped blank
// assignments, empty-interface assignments, and `type _ = ...` aliases) while
// preserving legitimate interface compliance assertions such as
// `var _ SomeInterface = (*Impl)(nil)`.
func countFakeModelAnchors(f *ast.File) int {
	count := 0
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		switch gd.Tok {
		case token.VAR:
			for _, spec := range gd.Specs {
				count += countFakeVarAnchorsInSpec(spec)
			}
		case token.TYPE:
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == "_" {
					count++
				}
			}
		}
	}
	return count
}

func countFakeVarAnchorsInSpec(spec ast.Spec) int {
	vs, ok := spec.(*ast.ValueSpec)
	if !ok {
		return 0
	}
	blankCount := 0
	for _, name := range vs.Names {
		if name.Name == "_" {
			blankCount++
		}
	}
	if blankCount == 0 {
		return 0
	}
	if vs.Type == nil || len(vs.Values) == 0 || isAnyTypeExpr(vs.Type) {
		return blankCount
	}
	if _, isPtr := vs.Type.(*ast.StarExpr); isPtr {
		return blankCount
	}
	return 0
}

func countBindCalls(f *ast.File) int {
	count := 0
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel := extractCallSelector(call.Fun)
		if sel == nil {
			return true
		}
		switch sel.Sel.Name {
		case "BindAndValidate":
			count++
		case "Bind", "BindPatch", "BindOptional",
			"RunJSON", "RunCreated", "RunJSONPatch", "RunOptional", "RunVoid":
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "pack" {
				count++
			}
		}
		return true
	})
	return count
}

// extractCallSelector unwraps generic type instantiations (f[T] or f[T, U])
// so AST checks recognize both inferred and explicitly instantiated calls.
func extractCallSelector(expr ast.Expr) *ast.SelectorExpr {
	switch fn := expr.(type) {
	case *ast.SelectorExpr:
		return fn
	case *ast.IndexExpr:
		sel, _ := fn.X.(*ast.SelectorExpr)
		return sel
	case *ast.IndexListExpr:
		sel, _ := fn.X.(*ast.SelectorExpr)
		return sel
	default:
		return nil
	}
}

func countPrivateBodyStructs(f *ast.File) int {
	count := 0
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			count += countPrivateTypeStructSpecs(d)
		case *ast.FuncDecl:
			count += countInlineBodyStructs(d.Body)
		}
	}
	return count
}

func countPrivateTypeStructSpecs(gd *ast.GenDecl) int {
	if gd.Tok != token.TYPE {
		return 0
	}
	count := 0
	for _, spec := range gd.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ast.IsExported(ts.Name.Name) {
			continue
		}
		if _, isStruct := ts.Type.(*ast.StructType); isStruct {
			count++
		}
	}
	return count
}

func countInlineBodyStructs(body *ast.BlockStmt) int {
	if body == nil {
		return 0
	}
	count := 0
	ast.Inspect(body, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if ok && st.Fields != nil && len(st.Fields.List) > 0 {
			count++
		}
		return true
	})
	return count
}

// countDuplicateHandlerHelpers flags handler glue helpers that must live
// exclusively in biz/pack, whether declared as package functions, receiver
// methods, or package variables.
func countDuplicateHandlerHelpers(f *ast.File) (int, []string) {
	var names []string
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if duplicateHandlerHelperNames[d.Name.Name] {
				names = append(names, d.Name.Name)
			}
		case *ast.GenDecl:
			names = append(names, collectDuplicateHelperVarNames(d)...)
		}
	}
	return len(names), names
}

func collectDuplicateHelperVarNames(gd *ast.GenDecl) []string {
	if gd.Tok != token.VAR {
		return nil
	}
	var names []string
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, ident := range vs.Names {
			if duplicateHandlerHelperNames[ident.Name] {
				names = append(names, ident.Name)
			}
		}
	}
	return names
}

func countMapStringAny(f *ast.File) int {
	count := 0
	ast.Inspect(f, func(n ast.Node) bool {
		mt, ok := n.(*ast.MapType)
		if !ok {
			return true
		}
		key, ok := mt.Key.(*ast.Ident)
		if !ok || key.Name != "string" {
			return true
		}
		if isAnyTypeExpr(mt.Value) {
			count++
		}
		return true
	})
	return count
}

func isAnyTypeExpr(expr ast.Expr) bool {
	switch val := expr.(type) {
	case *ast.Ident:
		return val.Name == "any"
	case *ast.InterfaceType:
		return val.Methods == nil || len(val.Methods.List) == 0
	default:
		return false
	}
}
