package main

import (
	"embed"
	"io/fs"
	"net/http"
)

// Home-screen icons and Web App Manifest for the Tailnet portal, so phones can
// add the portal to their home screen. Regenerate with scripts/generate-web-icons.py.
//
//go:embed webicons/*.png
var tailnetWebIcons embed.FS

const tailnetManifest = `{
  "id": "/",
  "name": "DevPortal",
  "short_name": "DevPortal",
  "lang": "ja",
  "start_url": "/",
  "scope": "/",
  "display": "standalone",
  "background_color": "#f4f7fb",
  "theme_color": "#f4f7fb",
  "icons": [
    {"src": "/icon-192.png", "sizes": "192x192", "type": "image/png", "purpose": "any"},
    {"src": "/icon-512.png", "sizes": "512x512", "type": "image/png", "purpose": "any"},
    {"src": "/icon-maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"}
  ]
}
`

func handleTailnetWebApp(mux *http.ServeMux) {
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write([]byte(tailnetManifest))
	})
	icons, _ := fs.Sub(tailnetWebIcons, "webicons")
	files := http.FileServerFS(icons)
	for _, name := range []string{"apple-touch-icon.png", "icon-192.png", "icon-512.png", "icon-maskable-512.png", "favicon-32.png"} {
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			files.ServeHTTP(w, r)
		})
	}
}
