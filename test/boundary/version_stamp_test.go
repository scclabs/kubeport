// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const versionPackagePath = "github.com/scclabs/kubeport/pkg/version"

var stampVariables = []string{"Version", "Commit", "BuildDate"}

// TestBinariesReferenceTheVersionStamp ensures both shipped binaries
// (cmd/kp-apiserver and kpctl via cli/cmd) import pkg/version and read all three
// -ldflags -X stamp variables from reachable entry points so the linker never
// strips them as dead code.
func TestBinariesReferenceTheVersionStamp(t *testing.T) {
	root := repoRoot(t)
	checkPackageEntry(t, filepath.Join(root, "cmd", "kp-apiserver"), "main")
	checkPackageEntry(t, filepath.Join(root, "cli", "cmd"), "NewVersionCommand")
}

func checkPackageEntry(t *testing.T, pkgDir, entryPoint string) {
	t.Helper()
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("read %s: %v", pkgDir, err)
	}

	type source struct {
		versionLocal string
		funcs        map[string]*ast.FuncDecl
	}

	fset := token.NewFileSet()
	sources := map[string]*source{}
	declOf := map[string]string{}

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(pkgDir, name)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		src := &source{funcs: map[string]*ast.FuncDecl{}}
		for _, imp := range file.Imports {
			if strings.Trim(imp.Path.Value, `"`) != versionPackagePath {
				continue
			}
			src.versionLocal = "version"
			if imp.Name != nil {
				src.versionLocal = imp.Name.Name
			}
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			src.funcs[fn.Name.Name] = fn
			declOf[fn.Name.Name] = path
		}
		sources[path] = src
	}

	if _, ok := declOf[entryPoint]; !ok {
		t.Fatalf("%s does not declare %s", pkgDir, entryPoint)
	}

	reachable := map[string]bool{entryPoint: true}
	reads := map[string]bool{}
	for queue := []string{entryPoint}; len(queue) > 0; {
		name := queue[0]
		queue = queue[1:]

		src := sources[declOf[name]]
		ast.Inspect(src.funcs[name], func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				if ident, ok := node.Fun.(*ast.Ident); ok {
					if _, local := declOf[ident.Name]; local && !reachable[ident.Name] {
						reachable[ident.Name] = true
						queue = append(queue, ident.Name)
					}
				}
			case *ast.SelectorExpr:
				if ident, ok := node.X.(*ast.Ident); ok && src.versionLocal != "" && ident.Name == src.versionLocal {
					reads[node.Sel.Name] = true
				}
			}
			return true
		})
	}

	for _, name := range stampVariables {
		if !reads[name] {
			t.Errorf("%s (%s) does not reference pkg/version.%s; linker -ldflags -X would drop it",
				pkgDir, entryPoint, name)
		}
	}
}
