package article

import (
	"testing"

	"github.com/google/uuid"
)

func TestPath(t *testing.T) {
	id := uuid.MustParse("01a24837-6dec-7e7d-8743-4da6e78894e5")
	for title, want := range map[string]string{
		"Beyond the Theorem Economy": "/articles/beyond-the-theorem-economy-4da6e78894e5",
		"  Über Straßen & Brötchen!": "/articles/uber-strassen-brotchen-4da6e78894e5",
		"日本語":                        "/articles/4da6e78894e5",
		"":                           "/articles/4da6e78894e5",
		"https://example.com/a":      "/articles/4da6e78894e5",
		"A title that goes on for much longer than any address should ever have to carry": "/articles/a-title-that-goes-on-for-much-longer-than-any-address-should-4da6e78894e5",
	} {
		if got := Path(id, title); got != want {
			t.Errorf("Path(%q) = %q, want %q", title, got, want)
		}
	}
}
