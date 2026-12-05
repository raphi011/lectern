package chrome_test

import (
	"os"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/chrome"
)

// TestRender needs a headless Chrome, e.g.
// docker run --rm -p 127.0.0.1:9222:9222 chromedp/headless-shell
// with LECTERN_TEST_CHROME_URL=http://127.0.0.1:9222.
func TestRender(t *testing.T) {
	endpoint := os.Getenv("LECTERN_TEST_CHROME_URL")
	if endpoint == "" {
		t.Skip("LECTERN_TEST_CHROME_URL not set")
	}
	page := `data:text/html,<title>App</title><main id="app"></main><script>document.getElementById("app").textContent = "Built by a script"</script>`
	res, err := chrome.New(endpoint).Render(t.Context(), page)
	if err != nil {
		t.Fatal(err)
	}
	if body := string(res.Body); !strings.Contains(body, `<main id="app">Built by a script</main>`) {
		t.Errorf("rendered page:\n%s", body)
	}
	if res.URL.Scheme != "data" {
		t.Errorf("URL = %v", res.URL)
	}
}
