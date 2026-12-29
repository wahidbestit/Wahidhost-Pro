package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// cloudflaredCmd membuat perintah cloudflared TANPA jendela konsol
// terlihat di Windows (prepareCmd: HideWindow + CREATE_NO_WINDOW).
// Output tunnel tetap tertangkap pipe ke log aplikasi; pengguna
// tidak lagi melihat jendela hitam kosong cloudflared.exe.
func cloudflaredCmd(exe string, args ...string) *exec.Cmd {
	cmd := exec.Command(exe, args...)
	prepareCmd(cmd)
	cmd.Stdin = nil
	return cmd
}

// findCloudflared mencari cloudflared: folder bin data, di samping exe, lalu PATH.
func findCloudflared() string {
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	candidates := []string{
		filepath.Join(dataDir(), "bin", name),
		filepath.Join(".", "bin", name),
		name,
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append([]string{
			filepath.Join(filepath.Dir(exe), name),
			filepath.Join(filepath.Dir(exe), "bin", name),
		}, candidates...)
	}
	for _, c := range candidates {
		if strings.Contains(c, string(os.PathSeparator)) {
			if fileExists(c) {
				abs, _ := filepath.Abs(c)
				return abs
			}
		} else if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

func cloudflaredDownloadURL() string {
	switch runtime.GOOS {
	case "windows":
		return "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe"
	case "darwin":
		return "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-darwin-amd64.tgz"
	default:
		return "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64"
	}
}

// downloadCloudflared mengunduh binary resmi Cloudflare ke folder bin data.
func downloadCloudflared(logs *logBuffer) (string, error) {
	if runtime.GOOS == "darwin" {
		return "", fmt.Errorf("di macOS pasang lewat Homebrew: brew install cloudflared")
	}
	url := cloudflaredDownloadURL()
	logs.add("Mengunduh cloudflared resmi dari %s", url)
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return "", fmt.Errorf("unduhan gagal: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unduhan gagal: HTTP %d", resp.StatusCode)
	}
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	dir := filepath.Join(dataDir(), "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	tmp := dst + ".download"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if n < 1024*1024 {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("file unduhan terlalu kecil (%d byte), kemungkinan gagal", n)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	_ = os.Chmod(dst, 0o755)
	logs.add("cloudflared terunduh (%d MB) ke %s", n/1024/1024, dst)
	return dst, nil
}

var trycloudflareRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

// tunnelEnabled: Quick Tunnel per proyek aktif di pengaturan?
func (r *runner) tunnelEnabled() bool {
	cfg := r.app.store.get()
	return cfg.Settings.TunnelMode == "quick" && cfg.Settings.MultiTunnel
}

// waitHealthyThenTunnel menunggu proyek benar-benar listening sebelum
// membuat URL publik. Selama proyek belum sehat/error, status publik
// "menunggu" — bukan "gagal" yang menyesatkan.
func (r *runner) waitHealthyThenTunnel(p Project, pr *projectRuntime, gen int, port int) {
	if !r.tunnelEnabled() {
		pr.state.mu.Lock()
		if pr.state.generation == gen {
			pr.state.TunnelStatus = "mati"
		}
		pr.state.mu.Unlock()
		return
	}
	pr.state.mu.Lock()
	if pr.state.generation == gen && pr.state.TunnelStatus != "online" {
		pr.state.TunnelStatus = "menunggu"
		pr.state.TunnelError = ""
	}
	pr.state.mu.Unlock()
	go func() {
		deadline := time.Now().Add(90 * time.Second)
		for {
			pr.state.mu.Lock()
			alive := pr.state.generation == gen && !pr.state.intentionalStop
			status := pr.state.Status
			pr.state.mu.Unlock()
			if !alive || status == "stopped" {
				return
			}
			if status == "error" {
				pr.state.mu.Lock()
				if pr.state.generation == gen {
					pr.state.TunnelStatus = "menunggu"
					pr.state.TunnelError = ""
					pr.state.PublicURL = ""
				}
				pr.state.mu.Unlock()
				return
			}
			if portListening(port) {
				pr.logs.add("Proyek sudah listening di port %d — menyiapkan URL publik…", port)
				r.maybeStartTunnel(p, pr, gen)
				return
			}
			if time.Now().After(deadline) {
				pr.logs.add("Proyek belum membuka port %d setelah 90 detik — URL publik menunggu. Periksa apakah aplikasi membaca env PORT / memakai port yang benar.", port)
				pr.state.mu.Lock()
				if pr.state.generation == gen && pr.state.TunnelStatus == "menunggu" {
					pr.state.TunnelError = "menunggu proyek membuka port " + fmt.Sprint(port)
				}
				pr.state.mu.Unlock()
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

// maybeStartTunnel menyalakan Quick Tunnel per proyek bila diaktifkan.
// Hanya dipanggil setelah proyek listening/sehat.
func (r *runner) maybeStartTunnel(p Project, pr *projectRuntime, gen int) {
	if !r.tunnelEnabled() {
		pr.state.mu.Lock()
		if pr.state.generation == gen {
			pr.state.TunnelStatus = "mati"
		}
		pr.state.mu.Unlock()
		return
	}
	exe := findCloudflared()
	if exe == "" {
		pr.state.mu.Lock()
		pr.state.TunnelStatus = "gagal"
		pr.state.TunnelError = "cloudflared belum ada — unduh di Pengaturan"
		pr.state.mu.Unlock()
		pr.logs.add("URL publik tidak dibuat: cloudflared belum ada. Unduh di menu Pengaturan.")
		return
	}
	go r.quickTunnel(p, pr, gen, exe)
}

func (r *runner) quickTunnel(p Project, pr *projectRuntime, gen int, exe string) {
	// Cloudflared uses %USERPROFILE%\\.cloudflared\\config.yml by default.
	// That file can contain a Named Tunnel's ingress rules; when inherited by
	// a Quick Tunnel, an unmatched trycloudflare hostname falls through to
	// http_status:404. Give each WahidHost Quick Tunnel an isolated config.
	quickConfig := filepath.Join(dataDir(), "cloudflared-quick.yml")
	if err := os.WriteFile(quickConfig, []byte("no-autoupdate: true\n"), 0o600); err != nil {
		pr.state.mu.Lock()
		if pr.state.generation == gen {
			pr.state.TunnelStatus = "gagal"
			pr.state.TunnelError = "gagal menyiapkan konfigurasi Quick Tunnel: " + err.Error()
		}
		pr.state.mu.Unlock()
		pr.logs.add("URL publik tidak dibuat: gagal menyiapkan konfigurasi Quick Tunnel: %v", err)
		return
	}
	for attempt := 1; attempt <= 3; attempt++ {
		pr.state.mu.Lock()
		if pr.state.generation != gen || pr.state.intentionalStop {
			pr.state.mu.Unlock()
			return
		}
		if pr.state.Status == "error" || pr.state.Status == "stopped" {
			// Proyeknya yang belum jalan — publik menunggu, bukan gagal.
			pr.state.TunnelStatus = "menunggu"
			pr.state.TunnelError = ""
			pr.state.PublicURL = ""
			pr.state.mu.Unlock()
			return
		}
		port := pr.state.Port
		pr.state.TunnelStatus = "menyiapkan"
		pr.state.TunnelError = ""
		pr.state.mu.Unlock()
		pr.logs.add("Menyiapkan URL publik (Quick Tunnel, percobaan %d/3)…", attempt)

		cmd := cloudflaredCmd(exe, "tunnel", "--config", quickConfig, "--no-autoupdate", "--url", fmt.Sprintf("http://127.0.0.1:%d", port))
		stdout, _ := cmd.StdoutPipe()
		stderr, _ := cmd.StderrPipe()
		if err := cmd.Start(); err != nil {
			pr.logs.add("cloudflared gagal jalan: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		pr.state.mu.Lock()
		pr.state.tunnelPid = cmd.Process.Pid
		pr.state.mu.Unlock()

		found := make(chan string, 1)
		registered := make(chan struct{}, 1)
		rateLimited := make(chan bool, 1)
		scan := func(rd io.Reader) {
			sc := bufio.NewScanner(rd)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				line := sc.Text()
				if m := trycloudflareRe.FindString(line); m != "" && !strings.EqualFold(m, "https://api.trycloudflare.com") {
					select {
					case found <- m:
					default:
					}
				}
				if strings.Contains(line, "Registered tunnel connection") {
					select {
					case registered <- struct{}{}:
					default:
					}
				}
				low := strings.ToLower(line)
				if strings.Contains(low, "rate limit") || strings.Contains(low, "429") || strings.Contains(low, "too many") {
					select {
					case rateLimited <- true:
					default:
					}
				}
				// Log tunnel diringkas agar tidak membanjiri.
				if strings.Contains(low, "error") || strings.Contains(low, "failed") {
					pr.logs.add("[tunnel] %s", line)
				}
			}
		}
		go scan(stdout)
		go scan(stderr)

		var url string
		connected := false
		timedOut := false
		timer := time.NewTimer(45 * time.Second)
		for url == "" || !connected {
			select {
			case candidate := <-found:
				url = candidate
			case <-registered:
				connected = true
			case <-rateLimited:
				timer.Stop()
				killTree(cmd.Process.Pid)
				_ = cmd.Wait()
				pr.state.mu.Lock()
				if pr.state.generation == gen {
					pr.state.TunnelStatus = "gagal"
					pr.state.TunnelError = "batas Quick Tunnel gratis tercapai (rate limit Cloudflare). Kurangi proyek yang menyala atau pakai Named Tunnel dengan domain sendiri."
				}
				pr.state.mu.Unlock()
				pr.logs.add("Quick Tunnel kena rate limit Cloudflare. Kurangi proyek menyala atau pakai Named Tunnel.")
				return
			case <-timer.C:
				timedOut = true
			}
			if timedOut {
				break
			}
		}
		timer.Stop()
		if timedOut {
			killTree(cmd.Process.Pid)
			_ = cmd.Wait()
			pr.logs.add("Koneksi Quick Tunnel belum terdaftar dalam 45 detik (percobaan %d/3)", attempt)
			time.Sleep(3 * time.Second)
			continue
		}

		pr.state.mu.Lock()
		if pr.state.generation == gen {
			pr.state.PublicURL = url
			pr.state.TunnelStatus = "online"
		}
		pr.state.mu.Unlock()
		pr.logs.add("URL publik online: %s", url)
		_ = cmd.Wait() // tunggu sampai tunnel mati/dihentikan
		pr.state.mu.Lock()
		if pr.state.generation == gen && !pr.state.intentionalStop {
			if pr.state.Status == "running" {
				pr.state.TunnelStatus = "gagal"
				pr.state.TunnelError = "tunnel terputus — Restart proyek untuk membuat URL publik baru"
			} else {
				// Proyek berhenti/error: publik menunggu proyek jalan.
				pr.state.TunnelStatus = "menunggu"
				pr.state.TunnelError = ""
			}
			pr.state.PublicURL = ""
		}
		pr.state.mu.Unlock()
		return
	}
	pr.state.mu.Lock()
	if pr.state.generation == gen {
		pr.state.TunnelStatus = "gagal"
		pr.state.TunnelError = "gagal membuat URL publik setelah 3 percobaan — periksa internet, lalu Restart proyek"
	}
	pr.state.mu.Unlock()
}

// ---------- Named Tunnel (domain tetap) ----------

type namedTunnel struct {
	mu     sync.Mutex
	pid    int
	status string // mati|menyiapkan|online|gagal
	errMsg string
}

func ensureNamedDNSRoute(tunnelID, domain string) error {
	exe := findCloudflared()
	if exe == "" {
		return fmt.Errorf("cloudflared belum ada")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	originCert := filepath.Join(home, ".cloudflared", "cert.pem")
	if !fileExists(originCert) {
		return fmt.Errorf("sertifikat Cloudflare untuk membuat DNS tidak ditemukan")
	}
	cmd := cloudflaredCmd(exe, "tunnel", "--origincert", originCert, "route", "dns", tunnelID, domain)
	out, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("%s", message)
	}
	return nil
}

func (a *app) restartNamedTunnel() error {
	a.stopNamedTunnel()
	return a.startNamedTunnel()
}

// writeNamedTunnelConfig builds an isolated ingress config for a locally
// managed Named Tunnel. It keeps Pro's routes separate from WinHost's
// %USERPROFILE%\\.cloudflared\\config.yml and forwards only configured
// project hostnames to Pro's gateway.
func writeNamedTunnelConfig(cfg Config) (string, error) {
	if cfg.Settings.NamedTunnelID == "" {
		return "", fmt.Errorf("ID Named Tunnel Pro belum dikonfigurasi")
	}
	credentials := filepath.Join(dataDir(), "cloudflared-named-credentials.json")
	if !fileExists(credentials) {
		return "", fmt.Errorf("kredensial Named Tunnel Pro tidak ditemukan di folder data")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "tunnel: %s\ncredentials-file: %s\ningress:\n", cfg.Settings.NamedTunnelID, strconv.Quote(credentials))
	count := 0
	for _, p := range cfg.Projects {
		if p.Domain == "" || isCLIOrScript(p.Kind) {
			continue
		}
		fmt.Fprintf(&b, "  - hostname: %s\n    service: http://127.0.0.1:%d\n", p.Domain, cfg.Settings.GatewayPort)
		count++
	}
	if count == 0 {
		return "", fmt.Errorf("belum ada proyek Pro dengan domain yang diatur")
	}
	b.WriteString("  - service: http_status:404\n")
	path := filepath.Join(dataDir(), "cloudflared-named.yml")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func (a *app) startNamedTunnel() error {
	cfg := a.store.get()
	// A locally-managed tunnel uses its tunnel ID and credentials file. It
	// does not need the API token that was used to create the tunnel. This
	// also lets the app restart under the same Windows user without relying
	// on DPAPI token decryption for normal tunnel operation.
	token := ""
	if cfg.Settings.NamedTunnelID == "" {
		if cfg.TokenEncrypted == "" {
			return fmt.Errorf("token Named Tunnel belum disimpan — isi di Pengaturan")
		}
		var err error
		token, err = decryptSecret(cfg.TokenEncrypted)
		if err != nil {
			return fmt.Errorf("token tersimpan tidak bisa dibuka di akun Windows ini — simpan ulang tokennya")
		}
	}
	exe := findCloudflared()
	if exe == "" {
		return fmt.Errorf("cloudflared belum ada — unduh dulu di Pengaturan")
	}
	a.named.mu.Lock()
	if a.named.pid > 0 {
		a.named.mu.Unlock()
		return nil
	}
	a.named.status = "menyiapkan"
	a.named.errMsg = ""
	a.named.mu.Unlock()

	args := []string{"tunnel"}
	if cfg.Settings.NamedTunnelID != "" {
		configPath, err := writeNamedTunnelConfig(cfg)
		if err != nil {
			a.named.mu.Lock()
			a.named.status = "gagal"
			a.named.errMsg = err.Error()
			a.named.mu.Unlock()
			return err
		}
		args = append(args, "--config", configPath)
	}
	args = append(args, "--no-autoupdate", "run")
	cmd := cloudflaredCmd(exe, args...)
	// Token lewat environment, bukan argumen (tidak tampil di daftar proses/log).
	if token != "" {
		cmd.Env = append(os.Environ(), "TUNNEL_TOKEN="+token)
	}
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		a.named.mu.Lock()
		a.named.status = "gagal"
		a.named.errMsg = err.Error()
		a.named.mu.Unlock()
		return err
	}
	a.named.mu.Lock()
	a.named.pid = cmd.Process.Pid
	a.named.mu.Unlock()
	a.gatewayLogs.add("Named Tunnel dimulai (domain tetap: %s)", cfg.Settings.NamedDomain)
	scan := func(rd io.Reader) {
		sc := bufio.NewScanner(rd)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if strings.Contains(line, "Registered tunnel connection") {
				a.named.mu.Lock()
				a.named.status = "online"
				a.named.mu.Unlock()
				a.gatewayLogs.add("Named Tunnel online — domain tetap siap diakses")
			}
			if strings.Contains(strings.ToLower(line), "error") {
				a.gatewayLogs.add("[named-tunnel] %s", line)
			}
		}
	}
	go scan(stdout)
	go scan(stderr)
	go func() {
		_ = cmd.Wait()
		a.named.mu.Lock()
		if a.named.pid == cmd.Process.Pid {
			a.named.pid = 0
			if a.named.status == "online" || a.named.status == "menyiapkan" {
				a.named.status = "gagal"
				a.named.errMsg = "proses tunnel berhenti — periksa token & internet"
			}
		}
		a.named.mu.Unlock()
	}()
	return nil
}

func (a *app) stopNamedTunnel() {
	a.named.mu.Lock()
	pid := a.named.pid
	a.named.pid = 0
	a.named.status = "mati"
	a.named.errMsg = ""
	a.named.mu.Unlock()
	if pid > 0 {
		killTree(pid)
	}
	a.gatewayLogs.add("Named Tunnel dimatikan")
}
