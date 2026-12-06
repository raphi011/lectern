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

// A fence that names its language is highlighted with classes, never inline
// styles; an unknown language or none renders plain, and markup in code
// stays text.
func TestMarkdownHighlights(t *testing.T) {
	var b strings.Builder
	src := "```go\nfunc main() {} // <script>\n```\n\n```nosuchlang\n<b>x</b>\n```\n\n```\nplain\n```\n"
	if err := markdown(src).Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, `class="chroma"`) || !strings.Contains(out, `<span class="kd">func</span>`) {
		t.Errorf("go block not highlighted:\n%s", out)
	}
	for _, bad := range []string{"style=", "<script", "<b>"} {
		if strings.Contains(out, bad) {
			t.Errorf("rendered code contains %q:\n%s", bad, out)
		}
	}
	if strings.Count(out, "<pre") != 3 {
		t.Errorf("want three code blocks:\n%s", out)
	}
}
