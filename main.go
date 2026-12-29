package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

// Ikon aplikasi yang sama dengan ikon exe (dihasilkan cmd/makeicon).
//
//go:embed assets/icon.ico
var iconICO []byte

//go:embed assets/icon-128.png
var iconPNG []byte

type app struct {
	store       *configStore
	runner      *runner
	gateway     *gateway
	gatewayLogs *logBuffer
	named       *namedTunnel
	startedAt   time.Time
	adminSrv    *http.Server

	gateMu       sync.Mutex
	gateSessions map[string]time.Time
	gateAttempts map[string][]time.Time
}

func newApp(dir string) (*app, error) {
	store, err := newConfigStore(dir)
	if err != nil {
		return nil, err
	}
	a := &app{
		store: store, gatewayLogs: newLogBuffer(1000),
		named: &namedTunnel{status: "mati"}, startedAt: time.Now(),
		gateSessions: map[string]time.Time{}, gateAttempts: map[string][]time.Time{},
	}
	a.runner = newRunner(a)
	a.gateway = &gateway{app: a}
	return a, nil
}

func (a *app) shutdown() {
	cfg := a.store.get()
	a.runner.stopAll(cfg.Projects)
	a.stopNamedTunnel()
	a.gateway.stop()
	if a.adminSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.adminSrv.Shutdown(ctx)
	}
	os.Exit(0)
}

// ---------- single instance + takeover versi lama ----------

type startupOutcome int

const (
	startupServe startupOutcome = iota
	startupAlreadyRunning
)

func probeHealth(port int) (string, bool) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var body struct {
		App     string `json:"app"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", false
	}
	return body.Version, body.App == appID
}

func requestQuit(port int) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post(fmt.Sprintf("http://127.0.0.1:%d/api/quit", port),
		"application/json", strings.NewReader("{}"))
	if err == nil {
		resp.Body.Close()
	}
}

// acquireListener: versi lama diminta berhenti lalu diambil alih;
// versi sama/lebih baru tidak dibunuh; port aplikasi lain tidak disentuh.
func acquireListener(port int, ownVersion string, timeout time.Duration) (net.Listener, startupOutcome, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		return ln, startupServe, nil
	}
	runningVersion, ours := probeHealth(port)
	if !ours {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, startupServe, fmt.Errorf("gagal menjalankan panel lokal: %w", err)
		}
		return ln, startupServe, nil
	}
	if compareVersions(runningVersion, ownVersion) >= 0 {
		return nil, startupAlreadyRunning, nil
	}
	requestQuit(port)
	deadline := time.Now().Add(timeout)
	for {
		ln, err = net.Listen("tcp", addr)
		if err == nil {
			return ln, startupServe, nil
		}
		if time.Now().After(deadline) {
			shown := runningVersion
			if shown == "" {
				shown = "lama"
			}
			return nil, startupServe, fmt.Errorf(
				"WahidHost Pro v%s yang lama masih berjalan dan tidak mau berhenti, jadi v%s belum bisa dibuka.\n\n"+
					"Buka tab WahidHost Pro yang lama di browser, klik Keluar di kanan atas, lalu jalankan lagi.",
				shown, ownVersion)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func main() {
	port := adminPort
	if v := os.Getenv("WAHIDHOST_ADMIN_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			port = n
		}
	}
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "--port=") {
			if n, err := strconv.Atoi(strings.TrimPrefix(arg, "--port=")); err == nil && n > 0 {
				port = n
			}
		}
		if arg == "--no-browser" {
			_ = os.Setenv("WAHIDHOST_NO_BROWSER", "1")
		}
	}

	ln, outcome, err := acquireListener(port, appVersion, 6*time.Second)
	if err != nil {
		showFatal(appName, err.Error())
		os.Exit(1)
	}
	if outcome == startupAlreadyRunning {
		openBrowser(fmt.Sprintf("http://127.0.0.1:%d", port))
		return
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d", actualPort)

	a, err := newApp(dataDir())
	if err != nil {
		showFatal(appName, "Gagal menyiapkan folder data: "+err.Error())
		os.Exit(1)
	}
	a.adminSrv = &http.Server{Handler: a.routes()}
	go func() { _ = a.adminSrv.Serve(ln) }()

	cfg := a.store.get()
	a.gatewayLogs.add("%s v%s dimulai — panel admin %s (hanya PC ini)", appName, appVersion, url)
	if cfg.Settings.AutoStart {
		if err := a.gateway.start(cfg.Settings.GatewayPort); err != nil {
			a.gatewayLogs.add("Gateway gagal start: %v", err)
		}
		var auto []Project
		for _, p := range cfg.Projects {
			if p.AutoStart {
				auto = append(auto, p)
			}
		}
		if len(auto) > 0 {
			a.gatewayLogs.add("Auto-start %d proyek…", len(auto))
			a.runner.startAll(auto)
		}
		if cfg.Settings.TunnelMode == "named" && (cfg.TokenEncrypted != "" || cfg.Settings.NamedTunnelID != "") {
			go func() {
				if err := a.startNamedTunnel(); err != nil {
					a.gatewayLogs.add("Named Tunnel gagal: %v", err)
				}
			}()
		}
	}
	openBrowser(url)
	select {} // jalan terus sampai Keluar / takeover
}
