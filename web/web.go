// Package web is the user interface that runs in the browser. It is plain HTML,
// CSS and JavaScript, with no build step and nothing from other servers, and it
// becomes part of the Go program. Its data comes from package api.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
)

//go:embed ui
var embedded embed.FS

// contentTypes are set by hand. Go would ask the system, and on Windows any
// program can change what that says. Browsers refuse scripts of a wrong type.
var contentTypes = map[string]string{
	"":       "text/html; charset=utf-8", // the path "/" is index.html
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".svg":   "image/svg+xml",
	".woff2": "font/woff2",
	".txt":   "text/plain; charset=utf-8", // the license of the fonts
}

// Handler serves the files of the user interface.
func Handler() http.Handler {
	files := http.FileServerFS(uiFiles())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "only GET is allowed here", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", contentTypes[path.Ext(r.URL.Path)])
		// Embedded files have no date, so a browser cannot ask whether they
		// have changed. After an update, it must not go on with the old ones.
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

func uiFiles() fs.FS {
	files, err := fs.Sub(embedded, "ui")
	if err != nil {
		panic(err) // only for an invalid path, and this one is fixed
	}
	return files
}
