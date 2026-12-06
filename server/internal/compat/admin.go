package compat

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed admin/*
var adminAssets embed.FS

// Admin serves the administration interface from the Musicano process.
func Admin() http.Handler {
	assets, err := fs.Sub(adminAssets, "admin")
	if err != nil {
		panic(err)
	}
	static := http.StripPrefix("/admin/", http.FileServerFS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/admin/", "/admin/admin.css", "/admin/admin.js":
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; media-src 'self' blob:; img-src 'self' blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		static.ServeHTTP(w, r)
	})
}
