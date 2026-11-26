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

package kubeutil

import (
	"testing"
	"time"
)

func TestParseCronMatchesPrevAndNext(t *testing.T) {
	expr, ok := ParseCron("30 7 * * 1-5")
	if !ok {
		t.Fatal("expected weekday 07:30 cron to parse")
	}
	// Monday 2026-11-23 07:35 UTC -> Prev should be 07:30 Monday, Next should be 07:30 Tuesday.
	now := time.Date(2026, 11, 23, 7, 35, 12, 0, time.UTC)
	prev, ok := expr.Prev(now, 7*24*time.Hour)
	if !ok || !prev.Equal(time.Date(2026, 11, 23, 7, 30, 0, 0, time.UTC)) {
		t.Fatalf("Prev = (%v, %v), want 2026-11-23 07:30", prev, ok)
	}
	next, ok := expr.Next(now, 7*24*time.Hour)
	if !ok || !next.Equal(time.Date(2026, 11, 24, 7, 30, 0, 0, time.UTC)) {
		t.Fatalf("Next = (%v, %v), want 2026-11-24 07:30", next, ok)
	}

	// Sunday specified as 7 matches Sunday (0).
	sun, ok := ParseCron("0 21 * * 7")
	if !ok {
		t.Fatal("expected DOW=7 cron to parse")
	}
	if !sun.Matches(time.Date(2026, 11, 22, 21, 0, 0, 0, time.UTC)) {
		t.Fatal("DOW=7 should match Sunday")
	}

	if _, ok := ParseCron("invalid cron"); ok {
		t.Fatal("expected invalid cron to fail")
	}
	if _, ok := ParseCron("61 * * * *"); ok {
		t.Fatal("expected out-of-range minute to fail")
	}
}

func TestLoadTimezoneFallback(t *testing.T) {
	sh := LoadTimezone("Asia/Shanghai", time.UTC)
	if sh.String() != "Asia/Shanghai" {
		t.Fatalf("tz = %s, want Asia/Shanghai", sh.String())
	}
	if got := LoadTimezone("Invalid/Zone", sh); got != sh {
		t.Fatalf("invalid tz = %s, want fallback %s", got, sh)
	}
	if got := LoadTimezone("", sh); got != sh {
		t.Fatalf("empty tz = %s, want fallback %s", got, sh)
	}
}
