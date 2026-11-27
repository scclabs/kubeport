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

// stampVariables are the three pkg/version variables the build injects.
var stampVariables = []string{"Version", "Commit", "BuildDate"}

// TestOperatorsReferenceTheVersionStamp keeps pkg/version's variables linked
// into every operator binary.
//
// The build stamp arrives as `-ldflags -X pkg/version.Commit=...`, and the
// linker applies -X only to a symbol the binary actually contains. pkg/version
// is nothing but three variables, so a binary that never reads them does not
// link the package at all and the flag is discarded *without a warning*: the
// build stays green and the image ships with no build identity. That is how
// kp-all-in-one lost its commit stamp while kpctl kept one, and no unit test
// can see it — only the linked artifact can.
//
// pkg/operators.Run logs all three at startup, which is what the three
// operator binaries depend on. This walks the package's call graph from Run
// rather than merely grepping the file: a read that only an unreachable
// function performs is dead code the linker drops just as readily, so it must
// not satisfy this test. It runs in the ordinary `go test ./...` loop, like the
// module firewall next door, because a guard that only runs in a separate
// command is a guard that gets skipped.
func TestOperatorsReferenceTheVersionStamp(t *testing.T) {
	root := repoRoot(t)
	pkgDir := filepath.Join(root, "pkg", "operators")

	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("read %s: %v", pkgDir, err)
	}

	type source struct {
		// versionLocal is the name pkg/version is bound to in this file, or ""
		// when the file does not import it.
		versionLocal string
		funcs        map[string]*ast.FuncDecl
	}

	fset := token.NewFileSet()
	sources := map[string]*source{} // by file path, the key declOf resolves to
	declOf := map[string]string{}   // package-level func name -> file path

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
			// Methods are skipped: a receiver-keyed name could collide with a
			// package-level function, and the entry point is a plain function.
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			src.funcs[fn.Name.Name] = fn
			declOf[fn.Name.Name] = path
		}
		sources[path] = src
	}

	const entryPoint = "Run"
	if _, ok := declOf[entryPoint]; !ok {
		t.Fatalf("pkg/operators no longer declares %s: this guard follows the entry point the three operator binaries call, so point it at whatever replaced it", entryPoint)
	}

	// Breadth-first over the same-package call graph, collecting the version
	// reads each reachable function performs.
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

	imported := false
	for _, src := range sources {
		if src.versionLocal != "" {
			imported = true
		}
	}
	if !imported {
		t.Fatalf("pkg/operators does not import %s: the linker would drop every -X build stamp, and the operator images would ship with no commit", versionPackagePath)
	}

	for _, name := range stampVariables {
		if !reads[name] {
			t.Errorf("nothing reachable from operators.%s reads the version package's %s: the linker drops -X for a variable the binary does not reference, so the operator images would ship without that stamp",
				entryPoint, name)
		}
	}
}
