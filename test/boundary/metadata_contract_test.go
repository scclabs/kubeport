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
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMetadataKeysLiveInWellknown keeps the gateway metadata contract in one
// place so handlers, caches, and k8sproxy cannot drift on annotation/label keys.
func TestMetadataKeysLiveInWellknown(t *testing.T) {
	root := repoRoot(t)
	forbidden := []string{
		"kubeport.scclabs.dev/created-by",
		"kubeport.scclabs.dev/volume-state",
		"kubeport.scclabs.dev/volume-role",
		"workspace.scclabs.dev/name",
		"workspace.scclabs.dev/identity-tier",
		"workspace.scclabs.dev/access-namespace",
		"workspace.scclabs.dev/access-role",
		"workspace.scclabs.dev/subject",
		"workspace.scclabs.dev/suspended",
		"workspace.scclabs.dev/access-frozen",
		"workspace.scclabs.dev/expires-at",
		"fileserver.scclabs.dev/last-active",
		"fileserver.scclabs.dev/ignore",
		"fileserver.scclabs.dev/fileserver",
		"voltrash.scclabs.dev/trashed-at",
		"voltrash.scclabs.dev/expire-at",
		"image.scclabs.dev/category",
		"image.scclabs.dev/framework",
		"image.scclabs.dev/cuda",
	}
	wellknownDir := filepath.Join(root, "pkg", "wellknown")

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "bin", "dist", "node_modules", "contracts":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if strings.HasPrefix(path, wellknownDir+string(os.PathSeparator)) {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		src := string(raw)
		for _, key := range forbidden {
			if strings.Contains(src, `"`+key+`"`) {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s hardcodes %q; add/reuse a wellknown constant instead", rel, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repository: %v", err)
	}
}
