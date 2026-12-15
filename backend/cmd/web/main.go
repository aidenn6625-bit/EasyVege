// Command web serves the static frontend for local development:
//
//	cd backend && go run ./cmd/web            # http://localhost:5500
//	go run ./cmd/web -dir ../frontend -addr :5500
//
// It is a plain file server with caching disabled, so edits show up on reload.
// Port 5500 matches the default ALLOWED_ORIGINS, so the browser may call the
// API on :8080. In production the frontend is hosted as static files (e.g. Vercel).
package main

import (
	"flag"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
)

func main() {
	dir := flag.String("dir", "../frontend", "directory to serve")
	addr := flag.String("addr", "localhost:5500", "listen address")
	flag.Parse()

	abs, err := filepath.Abs(*dir)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(abs, "index.html")); err != nil {
		log.Fatalf("%s has no index.html (run from backend/, or pass -dir)", abs)
	}

	// Windows can map .js to text/plain in the registry, which browsers refuse
	// for ES modules. Pin the types the frontend uses.
	for ext, typ := range map[string]string{
		".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
		".html": "text/html; charset=utf-8", ".svg": "image/svg+xml",
	} {
		mime.AddExtensionType(ext, typ)
	}

	files := http.FileServer(http.Dir(abs))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})

	log.Printf("serving %s at http://%s", abs, *addr)
	log.Fatal(http.ListenAndServe(*addr, handler))
}
