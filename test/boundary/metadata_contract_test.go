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

// TestMetadataKeysLiveInWellknown keeps the annotation/label contract in one
// place. These keys are read by independent operators and by the future
// kp-controller, so a stray literal in a handler or compiler is how the two
// sides silently drift apart.
func TestMetadataKeysLiveInWellknown(t *testing.T) {
	root := repoRoot(t)
	forbidden := []string{
		"kubeport.scclabs.dev/ssh-cidrs",
		"kubeport.scclabs.dev/parent-namespace",
		"kubeport.scclabs.dev/prewarm",
		"kubeport.scclabs.dev/runtime",
		"kubeport.scclabs.dev/ssh-identity-key-hash",
		"kubeport.scclabs.dev/display-name",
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
