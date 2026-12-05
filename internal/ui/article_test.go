package ui

import (
	"strings"
	"testing"
)

// Stored markdown comes from other people's pages: raw HTML and script
// links must not survive rendering.
func TestMarkdownIsSafe(t *testing.T) {
	var b strings.Builder
	src := "Hi <script>alert(1)</script> <img src=x onerror=alert(2)>\n\n[click](javascript:alert(3)) ![x](javascript:alert(4))\n\n| a |\n|---|\n| b |\n"
	if err := markdown(src).Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, bad := range []string{"<script", "onerror", "javascript:"} {
		if strings.Contains(out, bad) {
			t.Errorf("rendered markdown contains %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "<table>") {
		t.Errorf("tables not rendered:\n%s", out)
	}
}
