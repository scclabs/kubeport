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

package apiclient

import "testing"

func TestJoinWebDAVURLEscapesSpecialPathCharacters(t *testing.T) {
	got := joinWebDAVURL("https://files.example.com/", "/datasets/a b/c#1?x=2%20.txt")
	want := "https://files.example.com/datasets/a%20b/c%231%3Fx=2%2520.txt"
	if got != want {
		t.Fatalf("joinWebDAVURL = %q, want %q", got, want)
	}
	if root := joinWebDAVURL("https://files.example.com/", "/"); root != "https://files.example.com/" {
		t.Fatalf("joinWebDAVURL root = %q, want trailing slash", root)
	}
}
