package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

const (
	// The pages load only this server's scripts. Merchant and bank logos come
	// from other sites; styles are set inline by the charts and category colors.
	contentSecurityPolicy = "default-src 'self'; img-src 'self' https: data: blob:; font-src 'self' data:; " +
		"style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'self'; frame-ancestors 'self'"

	frontendPage = "index.html"
)

// frontendHandler serves the built frontend. Every path without a file is a
// page of the app, which finds its own way from the address.
func frontendHandler(files fs.FS) http.Handler {
	server := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if old, ok := strings.CutPrefix(r.URL.Path, "/next"); ok && (old == "" || old[0] == '/') {
			redirectFromNext(w, r, old)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		info, err := fs.Stat(files, name)
		if name != frontendPage && err == nil && !info.IsDir() {
			// Vite names these by their content.
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			server.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(name, "assets/") || strings.HasPrefix(name, "api/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, files, frontendPage)
	})
}

// redirectFromNext sends the addresses from when the app was under /next to
// where they are now. Leading slashes go, so it never leaves this server.
func redirectFromNext(w http.ResponseWriter, r *http.Request, rest string) {
	target := "/" + strings.TrimLeft(path.Clean("/"+rest), "/\\")
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// secured sets the headers every answer has.
func secured(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}
