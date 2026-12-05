package article

import "net/url"

// URLKey exposes link normalisation.
func URLKey(raw string) string {
	u, _ := url.Parse(raw)
	return urlKey(u)
}
