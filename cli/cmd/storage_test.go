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

package cmd

import "testing"

// TestParseFileRef pins the rule that decides whether a `cp` argument is a
// volume or a local path.
//
// Getting it wrong is not cosmetic: "./a:b" treated as a volume sends a local
// file name to the API server as a volume address, and "C:\x" on Windows would name a
// volume called "C" — so the colon must not be preceded by a path separator,
// and a drive letter has to stay local.
func TestParseFileRef(t *testing.T) {
	cases := []struct {
		in     string
		remote bool
		volume string
		path   string
		local  string
	}{
		{in: "lustre:/datasets/imagenet", remote: true, volume: "lustre", path: "/datasets/imagenet"},
		{in: "lustre:", remote: true, volume: "lustre", path: "/"},
		{in: "scratch:ckpt/w.pt", remote: true, volume: "scratch", path: "ckpt/w.pt"},
		{in: "./a:b", local: "./a:b"},
		{in: "/tmp/a:b", local: "/tmp/a:b"},
		{in: `C:\data\x.pt`, local: `C:\data\x.pt`},
		{in: "x.pt", local: "x.pt"},
	}
	for _, c := range cases {
		got, err := parseFileRef(c.in)
		if err != nil {
			t.Fatalf("parseFileRef(%q): %v", c.in, err)
		}
		if got.remote != c.remote {
			t.Fatalf("parseFileRef(%q).remote = %v, want %v", c.in, got.remote, c.remote)
		}
		if c.remote {
			if got.volume != c.volume || got.path != c.path {
				t.Fatalf("parseFileRef(%q) = %s:%s, want %s:%s", c.in, got.volume, got.path, c.volume, c.path)
			}
		} else if got.local != c.local {
			t.Fatalf("parseFileRef(%q).local = %q, want %q", c.in, got.local, c.local)
		}
	}
}

func TestParseFileRefEmpty(t *testing.T) {
	if _, err := parseFileRef(""); err == nil {
		t.Fatal("empty path accepted")
	}
}
