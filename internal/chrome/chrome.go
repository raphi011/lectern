// Package chrome loads pages in a headless Chrome over the DevTools
// protocol, for pages whose text only their scripts put there.
package chrome

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"

	"github.com/raphi011/lectern/internal/fetch"
)

const (
	// renderTimeout bounds loading one page.
	renderTimeout = 15 * time.Second
	// settle is how long scripts get after the load event.
	settle = 2 * time.Second
)

// Browser renders pages in a remote Chrome.
type Browser struct {
	endpoint string
}

// New returns a Browser for the Chrome whose DevTools endpoint is
// endpoint, e.g. http://chrome:9222. That Chrome must reach public
// addresses only: lectern does not filter the requests a page makes.
func New(endpoint string) *Browser { return &Browser{endpoint: endpoint} }

// Render loads rawURL and returns the page's HTML once its scripts ran.
func (b *Browser) Render(ctx context.Context, rawURL string) (fetch.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	actx, cancel := remote.NewAllocator(ctx, b.endpoint)
	defer cancel()
	// A browser context per page: no cookies or storage carry over between pages, users or other clients.
	cctx, cancel := chromedp.NewContext(actx, chromedp.WithNewBrowserContext())
	defer cancel()

	// shortcut: a fixed wait after load, not network idle; upgrade if pages come back half-built.
	if err := chromedp.Do(cctx, chromedp.Navigate(rawURL), chromedp.Sleep(settle)); err != nil {
		return fetch.Result{}, fmt.Errorf("chrome: render %s: %w", rawURL, err)
	}
	location, err := chromedp.Run(cctx, chromedp.Location())
	if err != nil {
		return fetch.Result{}, fmt.Errorf("chrome: render %s: %w", rawURL, err)
	}
	html, err := chromedp.Run(cctx, chromedp.OuterHTML(chromedp.CSS("html")))
	if err != nil {
		return fetch.Result{}, fmt.Errorf("chrome: render %s: %w", rawURL, err)
	}
	if len(html) > fetch.MaxPageBytes {
		return fetch.Result{}, fetch.ErrTooLarge
	}
	u, err := url.Parse(location)
	if err != nil {
		return fetch.Result{}, fmt.Errorf("chrome: render %s: location: %w", rawURL, err)
	}
	return fetch.Result{URL: u, ContentType: "text/html; charset=utf-8", Body: []byte(html)}, nil
}
