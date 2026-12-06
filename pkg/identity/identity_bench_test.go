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

package identity

import (
	"fmt"
	"testing"
)

func benchStoreAuthenticate(b *testing.B, numKeys int) {
	keys := make([]Key, numKeys)
	var targetSecret string
	for i := range keys {
		secret := fmt.Sprintf("kp_sk_bench_key_%06d", i)
		if i == numKeys-1 {
			targetSecret = secret
		}
		keys[i] = Key{
			Principal: Principal{
				User:       fmt.Sprintf("user-%d", i),
				KeyID:      fmt.Sprintf("k-%d", i),
				Namespaces: []string{"team-a"},
			},
			Hash: HashToken(secret),
		}
	}
	st, err := NewStore(keys, false)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := st.Authenticate(targetSecret); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStoreAuthenticate_Scale100(b *testing.B) {
	benchStoreAuthenticate(b, 100)
}

func BenchmarkStoreAuthenticate_Scale10000(b *testing.B) {
	benchStoreAuthenticate(b, 10000)
}
