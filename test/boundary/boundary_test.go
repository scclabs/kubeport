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
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modulePrefix = "github.com/scclabs/kubeport/modules/"

// TestModuleBoundaries asserts the architectural firewall independently of
// golangci-lint.
//
// depguard already fails `make lint`, but lint is a separate command that a
// hurried contributor can skip. This test runs in the normal `go test ./...`
// loop, so a cross-module import cannot merge even if lint never ran.
func TestModuleBoundaries(t *testing.T) {
	root := repoRoot(t)
	modulesDir := filepath.Join(root, "modules")

	entries, err := os.ReadDir(modulesDir)
	if err != nil {
		t.Fatalf("read modules dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no modules found: the module layout is part of the design, not optional")
	}

	fset := token.NewFileSet()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		module := entry.Name()
		dir := filepath.Join(modulesDir, module)

		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if parseErr != nil {
				return parseErr
			}
			rel, _ := filepath.Rel(root, path)
			for _, spec := range file.Imports {
				importPath := strings.Trim(spec.Path.Value, `"`)

				if importPath == "github.com/scclabs/kubeport/apiserver" ||
					strings.HasPrefix(importPath, "github.com/scclabs/kubeport/apiserver/") {
					t.Errorf("%s imports %s: a module must never depend on apiserver", rel, importPath)
				}

				if !strings.HasPrefix(importPath, modulePrefix) {
					continue
				}
				owner := strings.SplitN(strings.TrimPrefix(importPath, modulePrefix), "/", 2)[0]
				if owner != module {
					t.Errorf("%s imports modules/%s: a module may not import another module; share apis/ or pkg/ instead",
						rel, owner)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}

// TestModulesHaveAgentsDoc requires every module to document its own boundary
// for the next agent that lands in it.
func TestModulesHaveAgentsDoc(t *testing.T) {
	root := repoRoot(t)
	entries, err := os.ReadDir(filepath.Join(root, "modules"))
	if err != nil {
		t.Fatalf("read modules dir: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, "modules", entry.Name(), "AGENTS.md")
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("modules/%s has no AGENTS.md: agents need the module's scope and boundary rules", entry.Name())
			continue
		}
		if info.Size() < 200 {
			t.Errorf("modules/%s/AGENTS.md is too thin to be useful", entry.Name())
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}
