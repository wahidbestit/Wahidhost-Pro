package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectAllKinds(t *testing.T) {
	base := t.TempDir()
	cases := []struct {
		dir, kind string
		files     map[string]string
	}{
		{"statis", "static", map[string]string{"index.html": "<h1>halo</h1>"}},
		{"php", "php", map[string]string{"index.php": "<?php echo 1;"}},
		{"phppub", "php", map[string]string{"public/index.php": "<?php echo 1;"}},
		{"laravel", "laravel", map[string]string{"artisan": "", "composer.json": "{}"}},
		{"vite", "node", map[string]string{"package.json": `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"^5"}}`}},
		{"next", "node", map[string]string{"package.json": `{"scripts":{"dev":"next dev"},"dependencies":{"next":"14"}}`}},
		{"express", "node", map[string]string{"package.json": `{"scripts":{"start":"node server.js"},"dependencies":{"express":"^5"}}`}},
		{"goenv", "go", map[string]string{"go.mod": "module x\n", "main.go": "package main\nimport \"os\"\nvar _ = os.Getenv(\"PORT\")\n"}},
		{"gohard", "go", map[string]string{"go.mod": "module x\n", "main.go": "package main\nfunc main(){ r.Run(\":9091\") }\n"}},
		{"django", "django", map[string]string{"manage.py": "# django"}},
		{"flask", "flask", map[string]string{"app.py": "from flask import Flask\napp=Flask(__name__)\n"}},
		{"fastapi", "fastapi", map[string]string{"main.py": "from fastapi import FastAPI\napp=FastAPI()\n"}},
	}
	for _, c := range cases {
		root := filepath.Join(base, c.dir)
		for f, content := range c.files {
			write(t, filepath.Join(root, f), content)
		}
		d := detectProject(root)
		if d.Kind != c.kind {
			t.Errorf("%s: kind=%q mau %q (%+v)", c.dir, d.Kind, c.kind, d)
		}
		if c.dir == "gohard" && d.Port != 9091 {
			t.Errorf("go hardcoded port=%d mau 9091", d.Port)
		}
		if c.dir == "goenv" && d.Port != 0 {
			t.Errorf("go env PORT port=%d mau 0", d.Port)
		}
		if c.dir == "phppub" && !strings.Contains(d.Command, "-t public") {
			t.Errorf("php public command=%q", d.Command)
		}
		if c.dir == "vite" && !strings.Contains(d.Command, "{port}") {
			t.Errorf("vite command=%q", d.Command)
		}
	}
	// buildCommand kosong = otomatis + {port} diganti
	cmd := buildCommand(Project{Kind: "laravel", RootPath: filepath.Join(base, "laravel")}, 8124)
	if cmd != "php artisan serve --host=127.0.0.1 --port 8124" {
		t.Errorf("laravel command=%q", cmd)
	}
}

func TestConfigSaveLoadBackupRestoreToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WAHIDHOST_DATA_DIR", dir)
	store, err := newConfigStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := encryptSecret("token-rahasia-1234567890")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "token-rahasia") {
		t.Fatal("token tersimpan sebagai teks polos")
	}
	dec, err := decryptSecret(enc)
	if err != nil || dec != "token-rahasia-1234567890" {
		t.Fatalf("decrypt=%q err=%v", dec, err)
	}
	err = store.update(func(cfg *Config) error {
		cfg.Projects = append(cfg.Projects, Project{ID: "a1", Name: "Satu", Alias: "satu", Kind: "static", RootPath: dir})
		cfg.TokenEncrypted = enc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.createBackup(); err != nil {
		t.Fatal(err)
	}
	backups := store.backups()
	if len(backups) == 0 {
		t.Fatal("backup tidak dibuat")
	}
	// Ubah lalu pulihkan.
	_ = store.update(func(cfg *Config) error { cfg.Projects = nil; return nil })
	if len(store.get().Projects) != 0 {
		t.Fatal("proyek harusnya kosong sebelum restore")
	}
	if err := store.restoreBackup(backups[0]["name"].(string)); err != nil {
		t.Fatal(err)
	}
	if len(store.get().Projects) != 1 {
		t.Fatalf("restore gagal, proyek=%d", len(store.get().Projects))
	}
	// Muat ulang dari disk.
	store2, err := newConfigStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(store2.get().Projects) != 1 || store2.get().TokenEncrypted != enc {
		t.Fatal("config tidak termuat ulang dengan benar")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if strings.Contains(string(raw), "token-rahasia") {
		t.Fatal("token polos ada di config.json")
	}
}

func TestValidationDuplicateAliasDomain(t *testing.T) {
	all := []Project{{ID: "1", Name: "A", Alias: "toko", Domain: "toko.example.com"}}
	p := Project{Name: "B", Alias: "toko", Kind: "static", RootPath: "/tmp"}
	if err := validateProject(&p, all, ""); err == nil {
		t.Fatal("alias duplikat harus ditolak")
	}
	p2 := Project{Name: "B", Alias: "lain", Domain: "https://toko.example.com/path", Kind: "static", RootPath: "/tmp"}
	if err := validateProject(&p2, all, ""); err == nil {
		t.Fatal("domain duplikat harus ditolak")
	}
	p3 := Project{Name: "B", Alias: "lain", Domain: "bukan domain!", Kind: "static", RootPath: "/tmp"}
	if err := validateProject(&p3, all, ""); err == nil {
		t.Fatal("domain invalid harus ditolak")
	}
}

func testApp(t *testing.T) *app {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WAHIDHOST_DATA_DIR", dir)
	a, err := newApp(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Matikan tunnel di test.
	_ = a.store.update(func(cfg *Config) error {
		cfg.Settings.TunnelMode = "off"
		cfg.Settings.MultiTunnel = false
		return nil
	})
	return a
}

func addProject(t *testing.T, a *app, p Project) Project {
	t.Helper()
	p.ID = newID()
	err := a.store.update(func(cfg *Config) error {
		if err := validateProject(&p, cfg.Projects, ""); err != nil {
			return err
		}
		cfg.Projects = append(cfg.Projects, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestGatewayRoutingProxyStaticPortal(t *testing.T) {
	a := testApp(t)
	// Backend dinamis echo.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/dashboard", http.StatusFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"method": r.Method, "path": r.URL.Path, "body": string(body),
		})
	}))
	defer backend.Close()
	backendURL, _ := url.Parse(backend.URL)
	backendPort := 0
	fmt.Sscanf(backendURL.Port(), "%d", &backendPort)

	staticRoot := t.TempDir()
	write(t, filepath.Join(staticRoot, "index.html"), "<h1>static ok</h1>")
	write(t, filepath.Join(filepath.Dir(staticRoot), "secret-test.txt"), "jangan terbaca")

	proxy := addProject(t, a, Project{Name: "Dinamis", Alias: "app", Domain: "app.example.com", Kind: "proxy", InternalPort: backendPort})
	stat := addProject(t, a, Project{Name: "Statis", Alias: "web", Kind: "static", RootPath: staticRoot, SPA: true, IsDefault: true})
	if err := a.runner.start(proxy); err != nil {
		t.Fatal(err)
	}
	if err := a.runner.start(stat); err != nil {
		t.Fatal(err)
	}
	defer a.runner.stopAll(a.store.get().Projects)

	gwPort := freePort()
	if err := a.gateway.start(gwPort); err != nil {
		t.Fatal(err)
	}
	defer a.gateway.stop()
	base := fmt.Sprintf("http://127.0.0.1:%d", gwPort)
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	get := func(path string, headers map[string]string) (int, http.Header, string) {
		req, _ := http.NewRequest("GET", base+path, nil)
		for k, v := range headers {
			if k == "Host" {
				req.Host = v
			} else {
				req.Header.Set(k, v)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(b)
	}

	// Alias + strip prefix
	code, _, body := get("/app/hello", nil)
	if code != 200 || !strings.Contains(body, `"/hello"`) {
		t.Fatalf("alias proxy code=%d body=%s", code, body)
	}
	// POST diteruskan
	resp, err := client.Post(base+"/app/echo", "text/plain", strings.NewReader("halo=1"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "halo=1") || !strings.Contains(string(b), "POST") {
		t.Fatalf("POST proxy body=%s", b)
	}
	// Redirect rewrite
	code, hdr, _ := get("/app/redirect", nil)
	if code != 302 || hdr.Get("Location") != "/app/dashboard" {
		t.Fatalf("redirect code=%d loc=%q", code, hdr.Get("Location"))
	}
	// Aset absolut via Referer
	code, _, body = get("/_next/chunk.js", map[string]string{"Referer": base + "/app/page"})
	if code != 200 || !strings.Contains(body, "/_next/chunk.js") {
		t.Fatalf("referer asset code=%d body=%s", code, body)
	}
	// Domain routing
	code, _, body = get("/domain-test", map[string]string{"Host": "app.example.com"})
	if code != 200 || !strings.Contains(body, "/domain-test") {
		t.Fatalf("domain code=%d body=%s", code, body)
	}
	// Statis via alias + SPA fallback
	code, _, body = get("/web/", nil)
	if code != 200 || !strings.Contains(body, "static ok") {
		t.Fatalf("static code=%d body=%s", code, body)
	}
	code, _, body = get("/web/rute/spa", nil)
	if code != 200 || !strings.Contains(body, "static ok") {
		t.Fatalf("spa code=%d body=%s", code, body)
	}
	// Traversal ditolak
	code, _, body = get("/web/%2e%2e/secret-test.txt", nil)
	if code == 200 || strings.Contains(body, "jangan terbaca") {
		t.Fatalf("traversal bocor code=%d body=%s", code, body)
	}
	// Metode non-GET ke statis = 405
	req, _ := http.NewRequest("POST", base+"/web/", strings.NewReader("x"))
	resp2, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 405 {
		t.Fatalf("static POST code=%d mau 405", resp2.StatusCode)
	}
	// Root = default statis; portal eksplisit
	code, _, body = get("/", nil)
	if code != 200 || !strings.Contains(body, "static ok") {
		t.Fatalf("default root code=%d body=%s", code, body)
	}
	code, _, body = get("/?portal=1", nil)
	if code != 200 || !strings.Contains(body, "Dinamis") || !strings.Contains(body, "Statis") {
		t.Fatalf("portal code=%d body=%.200s", code, body)
	}
	// Health statis
	snap := a.runner.snapshot(stat.ID)
	if snap["status"] != "running" || snap["health"] != "sehat" {
		t.Fatalf("snapshot statis=%v", snap)
	}
}

func TestStartStopStaticAndCustomCommand(t *testing.T) {
	a := testApp(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "index.html"), "<h1>custom ok</h1>")
	stat := addProject(t, a, Project{Name: "S", Alias: "s", Kind: "static", RootPath: root, SPA: true})
	if err := a.runner.start(stat); err != nil {
		t.Fatal(err)
	}
	port := a.runner.runningPort(stat.ID)
	if port == 0 || !portListening(port) {
		t.Fatal("statis tidak listening")
	}
	a.runner.stop(stat.ID)
	time.Sleep(200 * time.Millisecond)
	if portListening(port) {
		t.Fatal("statis masih listening setelah stop")
	}

	// Custom command sungguhan (python3 http.server) bila tersedia.
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("python3 tidak ada")
	}
	custom := addProject(t, a, Project{
		Name: "C", Alias: "c", Kind: "custom", RootPath: root,
		Command: "python3 -m http.server {port} --bind 127.0.0.1",
	})
	if err := a.runner.start(custom); err != nil {
		t.Fatal(err)
	}
	defer a.runner.stop(custom.ID)
	cport := a.runner.runningPort(custom.ID)
	deadline := time.Now().Add(8 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", cport))
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if strings.Contains(string(body), "custom ok") {
				ok = true
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("custom command tidak melayani HTTP di port %d; log=%v", cport, a.runner.get(custom.ID).logs.all())
	}
	// Health check berkala menandai sehat.
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if a.runner.snapshot(custom.ID)["health"] == "sehat" {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if a.runner.snapshot(custom.ID)["health"] != "sehat" {
		t.Fatalf("health=%v", a.runner.snapshot(custom.ID)["health"])
	}
	a.runner.stop(custom.ID)
	time.Sleep(400 * time.Millisecond)
	if portListening(cport) {
		t.Fatal("custom masih listening setelah stop (process tree tidak mati)")
	}
}

func TestPortConflictMoved(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	port, moved := allocatePort(busy)
	if !moved || port == busy || port == 0 {
		t.Fatalf("allocatePort bentrok: port=%d moved=%v", port, moved)
	}
}

func TestQRGenerated(t *testing.T) {
	png, err := qrcode.Encode("http://192.168.1.10:8000/toko/", qrcode.Medium, 320)
	if err != nil {
		t.Fatal(err)
	}
	if len(png) < 500 || !bytes.HasPrefix(png, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("QR PNG tidak valid, %d byte", len(png))
	}
}

func TestTakeoverOldVersion(t *testing.T) {
	// Server "versi lama" di port bebas.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()
	srv := &http.Server{Handler: mux}
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"app": appID, "version": "2.2.0"})
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		go srv.Close()
	})
	go srv.Serve(ln)

	newLn, outcome, err := acquireListener(port, appVersion, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != startupServe || newLn == nil {
		t.Fatalf("takeover outcome=%v", outcome)
	}
	newLn.Close()

	// Versi sama: tidak dibunuh.
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port2 := ln2.Addr().(*net.TCPAddr).Port
	mux2 := http.NewServeMux()
	srv2 := &http.Server{Handler: mux2}
	mux2.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"app": appID, "version": appVersion})
	})
	go srv2.Serve(ln2)
	defer srv2.Close()
	_, outcome, err = acquireListener(port2, appVersion, time.Second)
	if err != nil || outcome != startupAlreadyRunning {
		t.Fatalf("same version outcome=%v err=%v", outcome, err)
	}
	if compareVersions("2.2.0", "3.0.0") != -1 || compareVersions("3.0.0", "3.0.0") != 0 {
		t.Fatal("compareVersions salah")
	}
}

func TestLegacyImport(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "config.json")
	write(t, legacyPath, `{
	  "gateway_port": 8000,
	  "cloudflare_token": "DPAPI:rahasia-lama",
	  "sites": [
	    {"name":"Toko Lama","root_path":"C:\\Koding\\toko","kind":"laravel","alias":"toko","domain":"toko.onebest.my.id","internal_port":8101,"is_default":true,"auto_start":true},
	    {"name":"Web Statis","path":"C:\\Koding\\web","type":"static","alias":"web","port":8102}
	  ]
	}`)
	res := parseLegacyConfig(legacyPath)
	if !res.Exists || res.Count != 2 {
		t.Fatalf("legacy parse=%+v", res)
	}
	if res.Projects[0].Kind != "laravel" || !res.Projects[0].IsDefault || res.Projects[0].InternalPort != 8101 {
		t.Fatalf("legacy proyek 1=%+v", res.Projects[0])
	}
	// Impor lewat API handler.
	a := testApp(t)
	req := httptest.NewRequest("POST", "/api/legacy/import",
		strings.NewReader(fmt.Sprintf(`{"path":%q,"mode":"merge"}`, legacyPath)))
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("import code=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(a.store.get().Projects) != 2 {
		t.Fatalf("impor proyek=%d", len(a.store.get().Projects))
	}
	if a.store.get().TokenEncrypted != "" {
		t.Fatal("token lama tidak boleh ikut terimpor")
	}
}

func TestPortalPasswordGate(t *testing.T) {
	a := testApp(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "index.html"), "<h1>rahasia</h1>")
	stat := addProject(t, a, Project{Name: "R", Alias: "r", Kind: "static", RootPath: root, IsDefault: true, SPA: true})
	if err := a.runner.start(stat); err != nil {
		t.Fatal(err)
	}
	defer a.runner.stop(stat.ID)
	salt := "testsalt"
	_ = a.store.update(func(cfg *Config) error {
		cfg.Settings.PortalPasswordSalt = salt
		cfg.Settings.PortalPasswordHash = hashPassword("kata-sandi-kuat", salt)
		return nil
	})
	gwPort := freePort()
	if err := a.gateway.start(gwPort); err != nil {
		t.Fatal(err)
	}
	defer a.gateway.stop()
	base := fmt.Sprintf("http://127.0.0.1:%d", gwPort)
	// Tanpa sesi: halaman gerbang, bukan isi proyek.
	resp, err := http.Get(base + "/r/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "rahasia") || !strings.Contains(string(body), "kata sandi") {
		t.Fatalf("gerbang bocor: %s", body)
	}
	// Login salah ditolak, login benar dapat cookie + akses.
	form := url.Values{"password": {"salah"}}
	resp, err = http.PostForm(base+"/__wahidhost/login", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("login salah code=%d", resp.StatusCode)
	}
	jar := &cookieJar{}
	client := &http.Client{Jar: jar}
	form.Set("password", "kata-sandi-kuat")
	resp, err = client.PostForm(base+"/__wahidhost/login", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = client.Get(base + "/r/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "rahasia") {
		t.Fatalf("setelah login harus bisa akses: %s", body)
	}
}

type cookieJar struct{ cookies []*http.Cookie }

func (j *cookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.cookies = append(j.cookies, cookies...)
}
func (j *cookieJar) Cookies(u *url.URL) []*http.Cookie { return j.cookies }

func TestAdminAPIAndXSSPortal(t *testing.T) {
	a := testApp(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "index.html"), "<h1>x</h1>")
	evil := addProject(t, a, Project{Name: "<script>alert(1)</script>", Alias: "evil", Kind: "static", RootPath: root, SPA: true})
	if err := a.runner.start(evil); err != nil {
		t.Fatal(err)
	}
	defer a.runner.stop(evil.ID)
	gwPort := freePort()
	if err := a.gateway.start(gwPort); err != nil {
		t.Fatal(err)
	}
	defer a.gateway.stop()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/?portal=1", gwPort))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "<script>alert(1)</script>") {
		t.Fatal("XSS di portal: nama proyek tidak di-escape")
	}
	// API status + QR lewat handler admin.
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"3.0.3"`) {
		t.Fatalf("status code=%d body=%.300s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "cloudflareTokenEnc") {
		t.Fatal("status membocorkan token terenkripsi")
	}
	req = httptest.NewRequest("GET", "/api/qr?text=http://127.0.0.1:8000/evil/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec = httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("qr code=%d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}
	// Admin dari IP non-localhost ditolak.
	req = httptest.NewRequest("GET", "/api/status", nil)
	req.RemoteAddr = "192.168.1.99:1234"
	rec = httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("admin LAN harus 403, dapat %d", rec.Code)
	}
}

func TestLogBufferSearchClear(t *testing.T) {
	lb := newLogBuffer(3)
	for i := 0; i < 5; i++ {
		lb.add("baris %d", i)
	}
	if len(lb.all()) != 3 {
		t.Fatalf("ring buffer=%d mau 3", len(lb.all()))
	}
	lb.clear()
	if len(lb.all()) != 0 {
		t.Fatal("clear gagal")
	}
}
