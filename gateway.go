package main

import (
	"crypto/subtle"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

type gateway struct {
	app  *app
	mu   sync.Mutex
	srv  *http.Server
	port int
}

func (g *gateway) start(port int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.srv != nil && g.port == port {
		return nil
	}
	if g.srv != nil {
		_ = g.srv.Close()
		g.srv = nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return fmt.Errorf("port gateway %d tidak bisa dipakai (mungkin aplikasi lain): %w", port, err)
	}
	g.srv = &http.Server{Handler: http.HandlerFunc(g.handle)}
	g.port = port
	go func() { _ = g.srv.Serve(ln) }()
	g.app.gatewayLogs.add("Gateway jalan di port %d — LAN: http://%s:%d", port, lanIP(), port)
	return nil
}

func (g *gateway) stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.srv != nil {
		_ = g.srv.Close()
		g.srv = nil
		g.app.gatewayLogs.add("Gateway dimatikan")
	}
}

func (g *gateway) running() (bool, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.srv != nil, g.port
}

// resolve menentukan proyek tujuan: domain > alias > Referer alias > default.
func (g *gateway) resolve(r *http.Request) (p *Project, aliasPrefix string) {
	cfg := g.app.store.get()
	host := normalizeDomain(r.Host)
	for i := range cfg.Projects {
		if isCLIOrScript(cfg.Projects[i].Kind) {
			continue // bukan website, tidak di-route gateway
		}
		if cfg.Projects[i].Domain != "" && (cfg.Projects[i].Domain == host || "www."+cfg.Projects[i].Domain == host) {
			return &cfg.Projects[i], ""
		}
	}
	seg := firstSegment(r.URL.Path)
	if seg != "" {
		for i := range cfg.Projects {
			if isCLIOrScript(cfg.Projects[i].Kind) {
				continue
			}
			if cfg.Projects[i].Alias == seg {
				return &cfg.Projects[i], "/" + seg
			}
		}
	}
	// Aset absolut (/_next/..., /build/...) dari halaman alias:
	// arahkan kembali ke proyek asal lewat Referer.
	if ref := r.Header.Get("Referer"); ref != "" {
		if u, err := url.Parse(ref); err == nil {
			refSeg := firstSegment(u.Path)
			for i := range cfg.Projects {
				if isCLIOrScript(cfg.Projects[i].Kind) {
					continue
				}
				if cfg.Projects[i].Alias == refSeg {
					return &cfg.Projects[i], "/" + refSeg
				}
			}
		}
	}
	if r.URL.Path == "/" || r.URL.Path == "" {
		for i := range cfg.Projects {
			if isCLIOrScript(cfg.Projects[i].Kind) {
				continue
			}
			if cfg.Projects[i].IsDefault {
				return &cfg.Projects[i], ""
			}
		}
	}
	return nil, ""
}

func firstSegment(p string) string {
	p = strings.TrimPrefix(p, "/")
	if i := strings.Index(p, "/"); i >= 0 {
		return p[:i]
	}
	return p
}

func (g *gateway) handle(w http.ResponseWriter, r *http.Request) {
	// Endpoint gerbang kata sandi.
	if r.URL.Path == "/__wahidhost/login" {
		g.handleGateLogin(w, r)
		return
	}
	if g.gateEnabled() && !g.gateSessionOK(r) {
		g.serveGatePage(w, r, "")
		return
	}
	// Portal eksplisit.
	if r.URL.Query().Get("portal") == "1" {
		g.servePortal(w, r)
		return
	}
	p, aliasPrefix := g.resolve(r)
	if p == nil {
		if r.URL.Path == "/" {
			g.servePortal(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	// /alias tanpa garis miring -> /alias/ agar aset relatif benar.
	if aliasPrefix != "" && r.URL.Path == aliasPrefix {
		http.Redirect(w, r, aliasPrefix+"/", http.StatusMovedPermanently)
		return
	}
	port := g.app.runner.runningPort(p.ID)
	if port == 0 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = offlineTmpl.Execute(w, map[string]any{"Name": p.Name})
		return
	}
	g.proxy(w, r, p, aliasPrefix, port)
}

func (g *gateway) proxy(w http.ResponseWriter, r *http.Request, p *Project, aliasPrefix string, port int) {
	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1, // streaming langsung, tidak dibaca ke RAM
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			if aliasPrefix != "" && strings.HasPrefix(req.URL.Path, aliasPrefix+"/") {
				req.URL.Path = strings.TrimPrefix(req.URL.Path, aliasPrefix)
				if req.URL.Path == "" {
					req.URL.Path = "/"
				}
			}
			// Host asli diteruskan (penting untuk Laravel/Next/domain).
			req.Header.Set("X-Forwarded-Host", r.Host)
			if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
				req.Header.Set("X-Forwarded-Proto", "https")
			} else {
				req.Header.Set("X-Forwarded-Proto", "http")
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			loc := resp.Header.Get("Location")
			if loc == "" || aliasPrefix == "" {
				return nil
			}
			u, err := url.Parse(loc)
			if err != nil {
				return nil
			}
			// Redirect absolut ke origin internal -> jadikan path alias.
			if u.Host == target.Host {
				u.Scheme, u.Host = "", ""
			}
			if u.Host == "" && strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(u.Path, aliasPrefix+"/") && u.Path != aliasPrefix {
				u.Path = aliasPrefix + u.Path
				resp.Header.Set("Location", u.String())
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			g.app.gatewayLogs.add("Proxy ke %s gagal: %v", p.Name, err)
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			rw.WriteHeader(http.StatusBadGateway)
			_ = offlineTmpl.Execute(rw, map[string]any{"Name": p.Name})
		},
	}
	proxy.ServeHTTP(w, r)
}

// ---------- portal hub ----------

var portalTmpl = template.Must(template.New("portal").Parse(`<!doctype html>
<html lang="id"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>
body{font-family:system-ui,Segoe UI,Roboto,sans-serif;margin:0;background:#0f172a;color:#e2e8f0}
.wrap{max-width:900px;margin:0 auto;padding:32px 16px}
h1{font-size:28px;margin:0 0 6px}.sub{color:#94a3b8;margin:0 0 24px}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(240px,1fr));gap:14px}
.card{background:#1e293b;border:1px solid #334155;border-radius:14px;padding:18px;text-decoration:none;color:inherit;display:block}
.card:hover{border-color:#38bdf8}
.card b{font-size:17px}.kind{color:#38bdf8;font-size:12px;text-transform:uppercase;letter-spacing:.06em}
.dot{display:inline-block;width:9px;height:9px;border-radius:50%;background:#22c55e;margin-right:6px}
.empty{background:#1e293b;border:1px dashed #475569;border-radius:14px;padding:28px;text-align:center;color:#94a3b8}
footer{color:#64748b;font-size:12px;margin-top:28px;text-align:center}
</style></head><body><div class="wrap">
<h1>{{.Title}}</h1><p class="sub">Pilih proyek yang sedang berjalan:</p>
{{if .Projects}}<div class="grid">
{{range .Projects}}<a class="card" href="/{{.Alias}}/"><div class="kind">{{.KindLabel}}</div><b><span class="dot"></span>{{.Name}}</b><div style="color:#94a3b8;margin-top:6px">/{{.Alias}}/</div></a>{{end}}
</div>{{else}}<div class="empty">Belum ada proyek yang berjalan.<br>Nyalakan proyek dari aplikasi WahidHost Pro di PC server.</div>{{end}}
<footer>WahidHost Pro v3.0.3</footer>
</div></body></html>`))

var offlineTmpl = template.Must(template.New("offline").Parse(`<!doctype html>
<html lang="id"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Name}} belum jalan</title>
<style>body{font-family:system-ui,Segoe UI,sans-serif;background:#0f172a;color:#e2e8f0;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
.box{background:#1e293b;border:1px solid #334155;border-radius:16px;padding:32px;max-width:420px;text-align:center;margin:16px}
a{color:#38bdf8}</style></head><body><div class="box">
<h1 style="font-size:22px">{{.Name}} belum jalan</h1>
<p style="color:#94a3b8">Proyek ini sedang mati atau masih menyiapkan. Nyalakan dari aplikasi WahidHost Pro di PC server, lalu muat ulang halaman ini.</p>
<p><a href="/?portal=1">Lihat proyek lain yang berjalan</a></p>
</div></body></html>`))

func (g *gateway) servePortal(w http.ResponseWriter, r *http.Request) {
	cfg := g.app.store.get()
	type item struct{ Name, Alias, KindLabel string }
	var items []item
	for _, p := range cfg.Projects {
		if g.app.runner.isRunning(p.ID) {
			items = append(items, item{p.Name, p.Alias, kindLabel(p.Kind)})
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = portalTmpl.Execute(w, map[string]any{"Title": cfg.Settings.PortalTitle, "Projects": items})
}

// ---------- gerbang kata sandi gateway/portal ----------

func (g *gateway) gateEnabled() bool {
	return g.app.store.get().Settings.PortalPasswordHash != ""
}

func (g *gateway) gateSessionOK(r *http.Request) bool {
	c, err := r.Cookie("wahidhost_gate")
	if err != nil || c.Value == "" {
		return false
	}
	g.app.gateMu.Lock()
	defer g.app.gateMu.Unlock()
	exp, ok := g.app.gateSessions[c.Value]
	return ok && time.Now().Before(exp)
}

var gateTmpl = template.Must(template.New("gate").Parse(`<!doctype html>
<html lang="id"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Masuk — {{.Title}}</title>
<style>body{font-family:system-ui,Segoe UI,sans-serif;background:#0f172a;color:#e2e8f0;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
.box{background:#1e293b;border:1px solid #334155;border-radius:16px;padding:32px;max-width:360px;width:90%}
input{width:100%;padding:12px;border-radius:10px;border:1px solid #475569;background:#0f172a;color:#e2e8f0;box-sizing:border-box;margin:10px 0}
button{width:100%;padding:12px;border:0;border-radius:10px;background:#0284c7;color:#fff;font-weight:700;cursor:pointer}
.err{color:#f87171}</style></head><body><div class="box">
<h1 style="font-size:20px;margin:0">{{.Title}}</h1>
<p style="color:#94a3b8">Halaman ini dilindungi kata sandi.</p>
{{if .Error}}<p class="err">{{.Error}}</p>{{end}}
<form method="post" action="/__wahidhost/login">
<input type="password" name="password" placeholder="Kata sandi" autofocus required>
<button type="submit">Masuk</button></form>
</div></body></html>`))

func (g *gateway) serveGatePage(w http.ResponseWriter, r *http.Request, errMsg string) {
	cfg := g.app.store.get()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if errMsg != "" {
		w.WriteHeader(http.StatusUnauthorized)
	}
	_ = gateTmpl.Execute(w, map[string]any{"Title": cfg.Settings.PortalTitle, "Error": errMsg})
}

func (g *gateway) handleGateLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	// Rate limit sederhana per IP: maks 10 percobaan / 5 menit.
	ip := clientIP(r)
	g.app.gateMu.Lock()
	now := time.Now()
	attempts := g.app.gateAttempts[ip]
	var recent []time.Time
	for _, t := range attempts {
		if now.Sub(t) < 5*time.Minute {
			recent = append(recent, t)
		}
	}
	g.app.gateAttempts[ip] = recent
	g.app.gateMu.Unlock()
	if len(recent) >= 10 {
		g.serveGatePage(w, r, "Terlalu banyak percobaan. Coba lagi dalam 5 menit.")
		return
	}
	cfg := g.app.store.get()
	pw := r.FormValue("password")
	ok := cfg.Settings.PortalPasswordHash != "" &&
		subtle.ConstantTimeCompare([]byte(hashPassword(pw, cfg.Settings.PortalPasswordSalt)), []byte(cfg.Settings.PortalPasswordHash)) == 1
	if !ok {
		g.app.gateMu.Lock()
		g.app.gateAttempts[ip] = append(g.app.gateAttempts[ip], now)
		g.app.gateMu.Unlock()
		g.serveGatePage(w, r, "Kata sandi salah.")
		return
	}
	token := newID() + newID() + newID()
	g.app.gateMu.Lock()
	g.app.gateSessions[token] = now.Add(12 * time.Hour)
	g.app.gateMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: "wahidhost_gate", Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: now.Add(12 * time.Hour),
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
