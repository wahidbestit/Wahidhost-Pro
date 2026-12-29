package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}

func prepareProjectForTunnel(p *Project, cfg *Config, all []Project, excludeID string) error {
	if err := validateProject(p, all, excludeID); err != nil {
		return err
	}
	if p.Domain == "" && !isCLIOrScript(p.Kind) && cfg.Settings.TunnelMode == "named" &&
		cfg.Settings.NamedTunnelID != "" && cfg.Settings.NamedDomain != "" {
		p.Domain = p.Alias + "." + cfg.Settings.NamedDomain
		return validateProject(p, all, excludeID)
	}
	return nil
}

func (a *app) refreshNamedProjectRoute(domain string) string {
	cfg := a.store.get()
	if domain == "" || cfg.Settings.TunnelMode != "named" || cfg.Settings.NamedTunnelID == "" {
		return ""
	}
	if err := ensureNamedDNSRoute(cfg.Settings.NamedTunnelID, domain); err != nil {
		return fmt.Sprintf("Proyek tersimpan, tetapi DNS %s belum diarahkan ke tunnel Pro: %v", domain, err)
	}
	if err := a.restartNamedTunnel(); err != nil {
		return fmt.Sprintf("DNS %s sudah diarahkan, tetapi tunnel Pro gagal memuat ulang: %v", domain, err)
	}
	return ""
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20))
	return dec.Decode(v)
}

// guardAdmin: panel admin hanya dari localhost + tolak Origin asing (CSRF).
func guardAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if ip != "127.0.0.1" && ip != "::1" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("panel admin hanya bisa dibuka dari PC ini"))
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if !strings.HasPrefix(origin, "http://127.0.0.1") && !strings.HasPrefix(origin, "http://localhost") {
				writeErr(w, http.StatusForbidden, fmt.Errorf("origin tidak diizinkan"))
				return
			}
		}
		next(w, r)
	}
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		_, _ = w.Write(indexHTML)
	}))
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(iconICO)
	})
	mux.HandleFunc("/icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(iconPNG)
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"app": appID, "name": appName, "version": appVersion})
	})
	mux.HandleFunc("/api/quit", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() {
			time.Sleep(150 * time.Millisecond)
			a.shutdown()
		}()
	}))
	mux.HandleFunc("/api/status", guardAdmin(a.handleStatus))
	mux.HandleFunc("/api/detect", guardAdmin(a.handleDetect))
	mux.HandleFunc("/api/browse-folder", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("metode tidak diizinkan"))
			return
		}
		path, err := pickProjectFolder()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"path": path})
	}))
	mux.HandleFunc("/api/projects", guardAdmin(a.handleProjects))
	mux.HandleFunc("/api/projects/", guardAdmin(a.handleProjectAction))
	mux.HandleFunc("/api/settings", guardAdmin(a.handleSettings))
	mux.HandleFunc("/api/settings/token", guardAdmin(a.handleToken))
	mux.HandleFunc("/api/settings/portal-password", guardAdmin(a.handlePortalPassword))
	mux.HandleFunc("/api/gateway/start", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		cfg := a.store.get()
		if err := a.gateway.start(cfg.Settings.GatewayPort); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/gateway/stop", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		a.gateway.stop()
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/tunnel/named/start", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		if err := a.startNamedTunnel(); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/tunnel/named/stop", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		a.stopNamedTunnel()
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/cloudflared/download", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		path, err := downloadCloudflared(a.gatewayLogs)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "path": path})
	}))
	mux.HandleFunc("/api/logs", guardAdmin(a.handleLogs))
	mux.HandleFunc("/api/qr", guardAdmin(a.handleQR))
	mux.HandleFunc("/api/backup", guardAdmin(a.handleBackup))
	mux.HandleFunc("/api/legacy/check", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Query().Get("path")
		if path == "" {
			path = legacyConfigPath()
		}
		writeJSON(w, 200, parseLegacyConfig(path))
	}))
	mux.HandleFunc("/api/legacy/import", guardAdmin(a.handleLegacyImport))
	mux.HandleFunc("/api/firewall", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		cfg := a.store.get()
		out, err := firewallAdd(cfg.Settings.GatewayPort)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "output": out})
	}))
	mux.HandleFunc("/api/autostart", guardAdmin(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err)
			return
		}
		if err := setAutostart(body.Enabled); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "enabled": autostartEnabled()})
	}))
	mux.HandleFunc("/api/dns-check", guardAdmin(a.handleDNSCheck))
	return mux
}

func (a *app) handleStatus(w http.ResponseWriter, r *http.Request) {
	cfg := a.store.get()
	gwRunning, gwPort := a.gateway.running()
	if !gwRunning {
		gwPort = cfg.Settings.GatewayPort
	}
	ip := lanIP()
	running := 0
	publicActive := 0
	projects := make([]map[string]any, 0, len(cfg.Projects))
	for _, p := range cfg.Projects {
		// Sembuhkan jenis tersimpan yang ternyata CLI/script
		// (mis. Suara Ku "flask") sejak panel dibuka.
		p, _ = a.runner.healAndPersist(p)
		rt := a.runner.snapshotFor(p)
		if rt["status"] == "running" && rt["oneShot"] != true {
			running++
		}
		publicURL := rt["publicUrl"].(string)
		if publicURL == "" && p.PublicURL != "" {
			publicURL = p.PublicURL
		}
		if publicURL != "" && rt["status"] == "running" {
			publicActive++
		}
		urls := map[string]string{
			"lan":     fmt.Sprintf("http://%s:%d/%s/", ip, gwPort, p.Alias),
			"gateway": fmt.Sprintf("http://127.0.0.1:%d/%s/", gwPort, p.Alias),
			"public":  publicURL,
		}
		if isCLIOrScript(p.Kind) {
			// Bukan website: tidak ada URL LAN/publik/domain.
			urls = map[string]string{"lan": "", "gateway": "", "public": ""}
			publicURL = ""
		}
		if p.Domain != "" && cfg.Settings.NamedDomain != "" {
			// Domain proyek diakses lewat Named Tunnel yang sama.
		}
		if p.Domain != "" && !isCLIOrScript(p.Kind) {
			urls["domain"] = "https://" + p.Domain
		}
		projects = append(projects, map[string]any{
			"project": p, "kindLabel": kindLabel(p.Kind), "runtime": rt, "urls": urls,
		})
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	cf := findCloudflared()
	legacy := parseLegacyConfig(legacyConfigPath())
	a.named.mu.Lock()
	namedStatus, namedErr := a.named.status, a.named.errMsg
	if namedStatus == "" {
		namedStatus = "mati"
	}
	a.named.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"app": appName, "version": appVersion,
		"uptimeSec": int64(time.Since(a.startedAt).Seconds()),
		"uptime":    formatUptime(int64(time.Since(a.startedAt).Seconds())),
		"ramMB":     ms.Alloc / 1024 / 1024,
		"gateway": map[string]any{
			"running": gwRunning, "port": gwPort, "lanIp": ip,
			"lanUrl": fmt.Sprintf("http://%s:%d", ip, gwPort),
		},
		"stats": map[string]any{
			"running": running, "total": len(cfg.Projects), "publicActive": publicActive,
		},
		"projects": projects,
		"settings": map[string]any{
			"gatewayPort": cfg.Settings.GatewayPort, "autoStart": cfg.Settings.AutoStart,
			"multiTunnel": cfg.Settings.MultiTunnel, "tunnelMode": cfg.Settings.TunnelMode,
			"namedDomain": cfg.Settings.NamedDomain, "theme": cfg.Settings.Theme,
			"portalTitle":       cfg.Settings.PortalTitle,
			"portalPasswordSet": cfg.Settings.PortalPasswordHash != "",
			"tokenSet":          cfg.TokenEncrypted != "", "tokenHint": cfg.TokenHint,
		},
		"cloudflared":    map[string]any{"found": cf != "", "path": cf},
		"namedTunnel":    map[string]any{"status": namedStatus, "error": namedErr},
		"legacy":         map[string]any{"exists": legacy.Exists, "path": legacy.Path, "count": legacy.Count},
		"autostartLogin": autostartEnabled(),
		"os":             runtime.GOOS,
	})
}

func (a *app) handleDetect(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, detectProject(strings.TrimSpace(body.Path)))
}

func (a *app) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, fmt.Errorf("metode tidak diizinkan"))
		return
	}
	var p Project
	if err := decodeJSON(r, &p); err != nil {
		writeErr(w, 400, err)
		return
	}
	p.ID = newID()
	p.CreatedAt = time.Now().Format(time.RFC3339)
	if p.Kind == "" && p.RootPath != "" {
		d := detectProject(p.RootPath)
		p.Kind = d.Kind
		if p.Command == "" {
			// Command dikosongkan = otomatis saat start; simpan hasil deteksi
			// hanya bila pengguna mengisinya. Di sini tetap kosong.
		}
		if p.InternalPort == 0 && d.Port > 0 {
			p.InternalPort = d.Port
		}
	}
	var startAfter bool
	err := a.store.update(func(cfg *Config) error {
		if err := prepareProjectForTunnel(&p, cfg, cfg.Projects, ""); err != nil {
			return err
		}
		if p.IsDefault {
			for i := range cfg.Projects {
				cfg.Projects[i].IsDefault = false
			}
		}
		cfg.Projects = append(cfg.Projects, p)
		return nil
	})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	_ = startAfter
	note := a.refreshNamedProjectRoute(p.Domain)
	result := map[string]any{"ok": true, "project": p}
	if note != "" {
		result["note"] = note
	}
	writeJSON(w, 201, result)
}

// /api/projects/{id}  PUT|DELETE ; /api/projects/{id}/start|stop|restart|duplicate
// /api/projects/start-all | stop-all
func (a *app) handleProjectAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/projects/")
	parts := strings.Split(rest, "/")
	if parts[0] == "start-all" {
		cfg := a.store.get()
		_ = a.gateway.start(cfg.Settings.GatewayPort)
		a.runner.startAll(cfg.Projects)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if parts[0] == "stop-all" {
		cfg := a.store.get()
		a.runner.stopAll(cfg.Projects)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	id := parts[0]
	p, ok := a.store.project(id)
	if !ok {
		writeErr(w, 404, fmt.Errorf("proyek tidak ditemukan"))
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "start":
			cfg := a.store.get()
			_ = a.gateway.start(cfg.Settings.GatewayPort)
			if err := a.runner.start(p); err != nil {
				writeErr(w, 400, err)
				return
			}
		case "run-once":
			if err := a.runner.runOnce(p); err != nil {
				writeErr(w, 400, err)
				return
			}
		case "stop":
			a.runner.stop(id)
		case "restart":
			if err := a.runner.restart(p); err != nil {
				writeErr(w, 400, err)
				return
			}
		case "install-deps":
			if err := a.runner.installDeps(p); err != nil {
				writeErr(w, 400, err)
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "note": "Install dependensi berjalan — lihat log proyek."})
			return
		case "duplicate":
			dup := p
			dup.ID = newID()
			dup.Name = p.Name + " (Salinan)"
			dup.Alias = ""
			dup.Domain = ""
			dup.IsDefault = false
			dup.InternalPort = 0
			err := a.store.update(func(cfg *Config) error {
				// Alias unik otomatis.
				base := slugify(dup.Name)
				dup.Alias = base
				for i := 2; ; i++ {
					dup.Alias = base
					if i > 2 || aliasTaken(cfg.Projects, dup.Alias) {
						dup.Alias = fmt.Sprintf("%s-%d", base, i-1)
					}
					if !aliasTaken(cfg.Projects, dup.Alias) {
						break
					}
				}
				if err := prepareProjectForTunnel(&dup, cfg, cfg.Projects, ""); err != nil {
					return err
				}
				cfg.Projects = append(cfg.Projects, dup)
				return nil
			})
			if err != nil {
				writeErr(w, 400, err)
				return
			}
			note := a.refreshNamedProjectRoute(dup.Domain)
			result := map[string]any{"ok": true, "project": dup}
			if note != "" {
				result["note"] = note
			}
			writeJSON(w, 201, result)
			return
		default:
			writeErr(w, 404, fmt.Errorf("aksi tidak dikenal"))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	switch r.Method {
	case http.MethodPut:
		var upd Project
		if err := decodeJSON(r, &upd); err != nil {
			writeErr(w, 400, err)
			return
		}
		upd.ID = id
		upd.CreatedAt = p.CreatedAt
		err := a.store.update(func(cfg *Config) error {
			if err := prepareProjectForTunnel(&upd, cfg, cfg.Projects, id); err != nil {
				return err
			}
			if upd.IsDefault {
				for i := range cfg.Projects {
					if cfg.Projects[i].ID != id {
						cfg.Projects[i].IsDefault = false
					}
				}
			}
			for i := range cfg.Projects {
				if cfg.Projects[i].ID == id {
					cfg.Projects[i] = upd
				}
			}
			return nil
		})
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		note := ""
		if upd.Domain != p.Domain {
			note = a.refreshNamedProjectRoute(upd.Domain)
		}
		result := map[string]any{"ok": true, "project": upd}
		if note != "" {
			result["note"] = note
		}
		writeJSON(w, 200, result)
	case http.MethodDelete:
		a.runner.stop(id) // hanya proses+config; file folder tidak disentuh
		err := a.store.update(func(cfg *Config) error {
			var out []Project
			for _, x := range cfg.Projects {
				if x.ID != id {
					out = append(out, x)
				}
			}
			cfg.Projects = out
			return nil
		})
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, fmt.Errorf("metode tidak diizinkan"))
	}
}

func aliasTaken(projects []Project, alias string) bool {
	for _, p := range projects {
		if p.Alias == alias {
			return true
		}
	}
	return false
}

func (a *app) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, fmt.Errorf("metode tidak diizinkan"))
		return
	}
	var body struct {
		GatewayPort int    `json:"gatewayPort"`
		AutoStart   bool   `json:"autoStart"`
		MultiTunnel bool   `json:"multiTunnel"`
		TunnelMode  string `json:"tunnelMode"`
		NamedDomain string `json:"namedDomain"`
		Theme       string `json:"theme"`
		PortalTitle string `json:"portalTitle"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	if body.GatewayPort < 1 || body.GatewayPort > 65535 {
		writeErr(w, 400, fmt.Errorf("port gateway harus 1-65535"))
		return
	}
	if body.TunnelMode != "quick" && body.TunnelMode != "named" && body.TunnelMode != "off" {
		writeErr(w, 400, fmt.Errorf("mode tunnel tidak valid"))
		return
	}
	body.NamedDomain = normalizeDomain(body.NamedDomain)
	if !validDomain(body.NamedDomain) {
		writeErr(w, 400, fmt.Errorf("domain tetap tidak valid"))
		return
	}
	oldPort := a.store.get().Settings.GatewayPort
	err := a.store.update(func(cfg *Config) error {
		cfg.Settings.GatewayPort = body.GatewayPort
		cfg.Settings.AutoStart = body.AutoStart
		cfg.Settings.MultiTunnel = body.MultiTunnel
		cfg.Settings.TunnelMode = body.TunnelMode
		cfg.Settings.NamedDomain = body.NamedDomain
		cfg.Settings.Theme = body.Theme
		if strings.TrimSpace(body.PortalTitle) != "" {
			cfg.Settings.PortalTitle = strings.TrimSpace(body.PortalTitle)
		}
		return nil
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if body.GatewayPort != oldPort {
		if running, _ := a.gateway.running(); running {
			a.gateway.stop()
			if err := a.gateway.start(body.GatewayPort); err != nil {
				writeErr(w, 500, err)
				return
			}
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *app) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		_ = a.store.update(func(cfg *Config) error {
			cfg.TokenEncrypted = ""
			cfg.TokenHint = ""
			return nil
		})
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	token := strings.TrimSpace(body.Token)
	if len(token) < 20 {
		writeErr(w, 400, fmt.Errorf("token terlalu pendek — salin token Named Tunnel dari dashboard Cloudflare"))
		return
	}
	enc, err := encryptSecret(token)
	if err != nil {
		// Gagal enkripsi = tolak simpan, jangan fallback ke teks polos/Base64.
		writeErr(w, 500, fmt.Errorf("token tidak disimpan karena enkripsi gagal: %w", err))
		return
	}
	hint := "••••" + token[len(token)-4:]
	_ = a.store.update(func(cfg *Config) error {
		cfg.TokenEncrypted = enc
		cfg.TokenHint = hint
		return nil
	})
	writeJSON(w, 200, map[string]any{"ok": true, "hint": hint})
}

func (a *app) handlePortalPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		_ = a.store.update(func(cfg *Config) error {
			cfg.Settings.PortalPasswordHash = ""
			cfg.Settings.PortalPasswordSalt = ""
			return nil
		})
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(body.Password) < 8 {
		writeErr(w, 400, fmt.Errorf("kata sandi gerbang minimal 8 karakter"))
		return
	}
	salt := newID() + newID()
	_ = a.store.update(func(cfg *Config) error {
		cfg.Settings.PortalPasswordSalt = salt
		cfg.Settings.PortalPasswordHash = hashPassword(body.Password, salt)
		return nil
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *app) handleLogs(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("project")
	q := strings.ToLower(r.URL.Query().Get("q"))
	var lines []string
	if id == "" || id == "gateway" {
		lines = a.gatewayLogs.all()
	} else {
		lines = a.runner.get(id).logs.all()
	}
	if r.Method == http.MethodDelete {
		if id == "" || id == "gateway" {
			a.gatewayLogs.clear()
		} else {
			a.runner.get(id).logs.clear()
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if q != "" {
		var out []string
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l), q) {
				out = append(out, l)
			}
		}
		lines = out
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=wahidhost-log.txt")
		_, _ = w.Write([]byte(strings.Join(lines, "\n")))
		return
	}
	if lines == nil {
		lines = []string{}
	}
	writeJSON(w, 200, map[string]any{"lines": lines})
}

func (a *app) handleQR(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 512 {
		writeErr(w, 400, fmt.Errorf("teks QR tidak valid"))
		return
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 320)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}

func (a *app) handleBackup(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Query().Get("action") {
	case "create":
		if err := a.store.createBackup(); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case "restore":
		var body struct {
			Name string `json:"name"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err)
			return
		}
		if err := a.store.restoreBackup(body.Name); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeJSON(w, 200, map[string]any{"backups": a.store.backups()})
	}
}

func (a *app) handleLegacyImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
		Mode string `json:"mode"` // merge | replace
	}
	_ = decodeJSON(r, &body)
	path := body.Path
	if path == "" {
		path = legacyConfigPath()
	}
	legacy := parseLegacyConfig(path)
	if !legacy.Exists {
		writeErr(w, 404, fmt.Errorf("config lama tidak ditemukan di %s", path))
		return
	}
	imported := 0
	err := a.store.update(func(cfg *Config) error {
		if body.Mode == "replace" {
			cfg.Projects = []Project{}
		}
		for _, p := range legacy.Projects {
			pp := p
			pp.ID = newID()
			if err := validateProject(&pp, cfg.Projects, ""); err != nil {
				// Alias/domain bentrok: beri alias unik, domain dikosongkan.
				pp.Domain = ""
				base := slugify(pp.Name)
				if base == "" {
					base = "proyek-impor"
				}
				pp.Alias = base
				for i := 2; aliasTaken(cfg.Projects, pp.Alias); i++ {
					pp.Alias = fmt.Sprintf("%s-%d", base, i)
				}
				if err := validateProject(&pp, cfg.Projects, ""); err != nil {
					continue
				}
			}
			if pp.IsDefault {
				for i := range cfg.Projects {
					cfg.Projects[i].IsDefault = false
				}
			}
			cfg.Projects = append(cfg.Projects, pp)
			imported++
		}
		return nil
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "imported": imported,
		"note": "Token Cloudflare lama tidak diimpor — isi ulang di Pengaturan bila memakai Named Tunnel."})
}

// handleDNSCheck: cek DNS domain (bantuan pengelolaan domain Cloudflare).
func (a *app) handleDNSCheck(w http.ResponseWriter, r *http.Request) {
	domain := normalizeDomain(r.URL.Query().Get("domain"))
	if domain == "" || !validDomain(domain) {
		writeErr(w, 400, fmt.Errorf("domain tidak valid"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	resolver := &net.Resolver{}
	ips, err := resolver.LookupIPAddr(ctx, domain)
	var list []string
	for _, ip := range ips {
		list = append(list, ip.IP.String())
	}
	cname, _ := resolver.LookupCNAME(ctx, domain)
	result := map[string]any{"domain": domain, "ips": list, "cname": cname}
	if err != nil {
		result["error"] = "DNS belum ditemukan / belum menyebar: " + err.Error()
		result["ok"] = false
	} else {
		result["ok"] = len(list) > 0
	}
	// Port check opsional.
	if pStr := r.URL.Query().Get("port"); pStr != "" {
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
			result["portFree"] = portFree(p)
			result["port"] = p
		}
	}
	writeJSON(w, 200, result)
}

var _ = os.Getenv
