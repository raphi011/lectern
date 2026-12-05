package auth_test

import (
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/auth"
)

func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := auth.NewLimiter(2, time.Minute, 3, func() time.Time { return now })

	// allowed counts how many of three attempts for key pass.
	allowed := func(key string) (n int) {
		for range 3 {
			if l.Allow(key) {
				n++
			}
		}
		return n
	}

	if n := allowed("a"); n != 2 {
		t.Fatalf("%d attempts allowed, want a burst of 2", n)
	}
	if !l.Allow("b") {
		t.Error("an empty bucket blocked another key")
	}
	now = now.Add(time.Minute)
	if n := allowed("a"); n != 1 {
		t.Errorf("%d attempts allowed an interval later, want 1", n)
	}
	// A refund gives one attempt back, and never more than the burst.
	l.Refund("a")
	if n := allowed("a"); n != 1 {
		t.Errorf("%d attempts allowed after a refund, want 1", n)
	}
	for range 5 {
		l.Refund("a")
	}
	if n := allowed("a"); n != 2 {
		t.Errorf("%d attempts allowed after five refunds, want the burst of 2", n)
	}
	l.Refund("unknown")

	// Buckets that have refilled are forgotten.
	now = now.Add(time.Hour)
	l.Allow("c")
	if n := l.Len(); n != 1 {
		t.Errorf("after the sweep: %d keys, want 1", n)
	}
	// A flood of keys cannot grow the map past maxKeys.
	for _, k := range []string{"d", "e", "f", "g"} {
		if !l.Allow(k) {
			t.Errorf("new key %s refused", k)
		}
	}
	if n := l.Len(); n > 3 {
		t.Errorf("%d keys, want at most 3", n)
	}
}
