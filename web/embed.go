// Package web serves the Vite build embedded in the engine.
package web

import (
	"embed"
	"io"
	"net/http"
	"strings"
	"time"
)

// Include .gitkeep so Go-only builds work before the first Vite build.
//
//go:embed all:dist
var dist embed.FS

// Serve handles the UI on unmatched routes. Leave misses untouched so Gin
// sends its normal 404. Navigation within the app uses URL fragments.
func Serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return
	}
	name := r.URL.Path
	switch {
	case name == "/":
		name = "/index.html"
	case !strings.HasPrefix(name, "/assets/"):
		return
	}

	// Do not clean paths. embed.FS rejects empty, "." and ".." segments.
	f, err := dist.Open("dist" + name)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	content, ok := f.(io.ReadSeeker)
	if !ok { // Directories are not seekable.
		return
	}

	const policy = "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'none'"
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.HasSuffix(name, ".woff2") {
		// The scratch image has no system MIME database.
		w.Header().Set("Content-Type", "font/woff2")
	}
	http.ServeContent(w, r, name, time.Time{}, content)
}
