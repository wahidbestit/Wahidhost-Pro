package main

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// staticHandler melayani folder statis dengan aman:
// - hanya GET/HEAD (lainnya 405)
// - directory traversal & symlink keluar root ditolak
// - SPA fallback ke index.html untuk rute tanpa file
func staticHandler(root string, spa bool) http.Handler {
	absRoot, _ := filepath.Abs(root)
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Metode tidak diizinkan untuk website statis", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		target := filepath.Join(absRoot, filepath.FromSlash(clean))
		// Cek traversal sebelum menyentuh filesystem lebih jauh.
		if target != absRoot && !strings.HasPrefix(target, absRoot+string(os.PathSeparator)) {
			http.Error(w, "403 — akses di luar folder proyek ditolak", http.StatusForbidden)
			return
		}
		info, err := os.Stat(target)
		if err == nil && info.IsDir() {
			target = filepath.Join(target, "index.html")
			info, err = os.Stat(target)
		}
		if err != nil {
			// Path ter-encode seperti %2e%2e sudah di-decode net/http;
			// bila hasil clean masih mencoba keluar, tolak eksplisit.
			if strings.Contains(r.URL.Path, "..") {
				http.Error(w, "403 — akses di luar folder proyek ditolak", http.StatusForbidden)
				return
			}
			if spa && !strings.Contains(path.Base(clean), ".") {
				target = filepath.Join(absRoot, "index.html")
				info, err = os.Stat(target)
			}
			if err != nil {
				http.NotFound(w, r)
				return
			}
		}
		// Symlink tidak boleh menunjuk keluar root.
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			if resolved != absRoot && !strings.HasPrefix(resolved, absRoot+string(os.PathSeparator)) {
				http.Error(w, "403 — symlink keluar folder proyek ditolak", http.StatusForbidden)
				return
			}
			target = resolved
		}
		if strings.HasSuffix(target, "index.html") {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		f, err := os.Open(target)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, _ := f.Stat()
		http.ServeContent(w, r, filepath.Base(target), st.ModTime(), f)
	})
}
