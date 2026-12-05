package ui

import "encoding/json"

// Manifest returns the web app manifest. Its share target opens the save
// page with what another app shares.
func Manifest() []byte {
	icon := func(name, sizes, typ string) map[string]string {
		return map[string]string{"src": Asset(name), "sizes": sizes, "type": typ}
	}
	b, err := json.Marshal(map[string]any{
		"name":             "Lectern",
		"short_name":       "Lectern",
		"start_url":        "/library",
		"scope":            "/",
		"display":          "standalone",
		"background_color": groundLight,
		"theme_color":      groundLight,
		"icons": []map[string]string{
			icon("img/icon-192.png", "192x192", "image/png"),
			icon("img/icon-512.png", "512x512", "image/png"),
			icon("img/icon.svg", "any", "image/svg+xml"),
		},
		"share_target": map[string]any{
			"action": "/save",
			"method": "GET",
			"params": map[string]string{"title": "title", "text": "text", "url": "url"},
		},
	})
	if err != nil {
		panic(err)
	}
	return b
}
