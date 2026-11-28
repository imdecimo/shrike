package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var embedded embed.FS

func Handler() http.Handler {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return unavailable()
	}
	return New(sub)
}

func New(fsys fs.FS) http.Handler {
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" || p == "." {
			serveIndex(fsys, w, r)
			return
		}
		if info, err := fs.Stat(fsys, p); err == nil && !info.IsDir() {
			files.ServeHTTP(w, r)
			return
		}
		if strings.Contains(path.Base(p), ".") {
			http.NotFound(w, r)
			return
		}
		serveIndex(fsys, w, r)
	})
}

func serveIndex(fsys fs.FS, w http.ResponseWriter, _ *http.Request) {
	body, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		http.Error(w, "前端尚未构建，请运行 pnpm -C web build", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(body)
}

func unavailable() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "前端尚未构建，请运行 pnpm -C web build", http.StatusServiceUnavailable)
	})
}
