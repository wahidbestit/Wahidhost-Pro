package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var oneShotTimeout = 5 * time.Minute

type runtimeState struct {
	mu              sync.Mutex
	Status          string // stopped|starting|running|error|stopping|cli|done
	PID             int
	Port            int
	PortMoved       bool
	StartedAt       time.Time
	Restarts        int
	LastError       string // diagnosis ramah, bukan exit status mentah
	Detail          string // interpreter/entry terpilih
	Health          string // sehat|belum|gagal|-
	PublicURL       string
	TunnelStatus    string // mati|menunggu|menyiapkan|online|gagal
	TunnelError     string
	Installing      bool
	InstallStatus   string
	OneShot         bool
	ExitCode        int
	everHealthy     bool
	timedOut        bool
	cmdPid          int
	staticSrv       *http.Server
	tunnelPid       int
	intentionalStop bool
	generation      int
}

type projectRuntime struct {
	state *runtimeState
	logs  *logBuffer
}

type runner struct {
	app *app
	mu  sync.Mutex
	rt  map[string]*projectRuntime
}

func newRunner(a *app) *runner {
	return &runner{app: a, rt: map[string]*projectRuntime{}}
}

func (r *runner) get(id string) *projectRuntime {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pr, ok := r.rt[id]; ok {
		return pr
	}
	pr := &projectRuntime{
		state: &runtimeState{Status: "stopped", Health: "-", TunnelStatus: "mati"},
		logs:  newLogBuffer(1000),
	}
	r.rt[id] = pr
	return pr
}

func (r *runner) snapshot(id string) map[string]any {
	return r.snapshotFor(Project{ID: id})
}

func (r *runner) snapshotFor(p Project) map[string]any {
	pr := r.get(p.ID)
	lines := pr.logs.all()
	tail := lines
	if len(tail) > 3 {
		tail = tail[len(tail)-3:]
	}
	if tail == nil {
		tail = []string{}
	}
	warning := ""
	detailFallback := ""
	if isCLIOrScript(p.Kind) && p.RootPath != "" {
		det := detectProject(p.RootPath)
		warning = det.Warning
		if det.Entry != "" {
			detailFallback = "File utama: " + det.Entry
			if det.Python != "" {
				detailFallback = "Python: " + det.Python + " · file utama: " + det.Entry
			}
		}
	}
	pr.state.mu.Lock()
	defer pr.state.mu.Unlock()
	uptime := int64(0)
	if !pr.state.StartedAt.IsZero() && pr.state.Status == "running" {
		uptime = int64(time.Since(pr.state.StartedAt).Seconds())
	}
	detail := pr.state.Detail
	if detail == "" {
		detail = detailFallback
	}
	diagnosis := pr.state.LastError
	if diagnosis == "" && pr.state.Status == "cli" {
		diagnosis = warning
	}
	return map[string]any{
		"status": pr.state.Status, "pid": pr.state.PID, "port": pr.state.Port,
		"portMoved": pr.state.PortMoved, "uptimeSec": uptime,
		"uptime": formatUptime(uptime), "restarts": pr.state.Restarts,
		"lastError": pr.state.LastError, "diagnosis": diagnosis,
		"warning": warning, "oneShot": pr.state.OneShot || isCLIOrScript(p.Kind),
		"exitCode": pr.state.ExitCode,
		"detail":   detail, "health": pr.state.Health,
		"publicUrl": pr.state.PublicURL, "tunnelStatus": pr.state.TunnelStatus,
		"tunnelError":     pr.state.TunnelError,
		"logTail":         tail,
		"installing":      pr.state.Installing,
		"installStatus":   pr.state.InstallStatus,
		"depsInstallable": depsInstallable(p),
	}
}

func (r *runner) isRunning(id string) bool {
	pr := r.get(id)
	pr.state.mu.Lock()
	defer pr.state.mu.Unlock()
	return !pr.state.OneShot && (pr.state.Status == "running" || pr.state.Status == "starting")
}

func (r *runner) runningPort(id string) int {
	pr := r.get(id)
	pr.state.mu.Lock()
	defer pr.state.mu.Unlock()
	if !pr.state.OneShot && (pr.state.Status == "running" || pr.state.Status == "starting") {
		return pr.state.Port
	}
	return 0
}

// allocatePort memilih port internal: pakai yang diminta bila bebas,
// bila bentrok pindah ke port bebas dan tandai PortMoved.
func allocatePort(want int) (port int, moved bool) {
	if want > 0 && portFree(want) {
		return want, false
	}
	if want > 0 {
		return freePort(), true
	}
	return freePort(), false
}

// tunnelWaitingStatus: status publik saat proyek belum sehat.
func (r *runner) tunnelWaitingStatus() string {
	if r.tunnelEnabled() {
		return "menunggu"
	}
	return "mati"
}

// healAndPersist memperbarui jenis proyek tersimpan yang ternyata
// CLI/script (mis. Suara Ku "flask" -> "cli") tanpa menghapus
// proyek/config pengguna.
func (r *runner) healAndPersist(p Project) (Project, Detection) {
	healed, det, changed := healProjectKind(p)
	if !changed {
		return p, det
	}
	if r.app != nil && r.app.store != nil && p.ID != "" {
		_ = r.app.store.update(func(cfg *Config) error {
			for i := range cfg.Projects {
				if cfg.Projects[i].ID == p.ID {
					cfg.Projects[i].Kind = healed.Kind
				}
			}
			return nil
		})
	}
	pr := r.get(p.ID)
	pr.logs.add("Jenis proyek diperbarui otomatis: %s → %s. %s", kindLabel(p.Kind), kindLabel(healed.Kind), det.Warning)
	return healed, det
}

func (r *runner) start(p Project) error { return r.startMode(p, false) }

// runOnce menjalankan proyek CLI/script sekali (stdin tertutup,
// output ke log, tanpa tunnel). Untuk melihat output saja.
func (r *runner) runOnce(p Project) error { return r.startMode(p, true) }

func (r *runner) startMode(p Project, runOnce bool) error {
	p, det := r.healAndPersist(p)
	pr := r.get(p.ID)
	oneShot := runOnce || p.Kind == "script"
	if p.Kind == "cli" && !runOnce {
		// Start pada program CLI: tidak spawn proses berulang,
		// langsung status + diagnosis khusus, tanpa tunnel.
		pr.state.mu.Lock()
		pr.state.generation++
		pr.state.Status = "cli"
		pr.state.OneShot = true
		pr.state.Health = "-"
		pr.state.Port = 0
		pr.state.PublicURL = ""
		pr.state.TunnelStatus = "mati"
		pr.state.TunnelError = ""
		pr.state.LastError = det.Warning
		if pr.state.LastError == "" {
			pr.state.LastError = cliWarning(det.Entry, "")
		}
		if det.Entry != "" {
			pr.state.Detail = "File utama: " + det.Entry
			if det.Python != "" {
				pr.state.Detail = "Python: " + det.Python + " · file utama: " + det.Entry
			}
		}
		pr.state.mu.Unlock()
		pr.logs.add("%s", det.Warning)
		pr.logs.add("Proses tidak dijalankan sebagai server. Klik Jalankan Sekali bila hanya ingin melihat output-nya di log.")
		return nil
	}
	pr.state.mu.Lock()
	if pr.state.Status == "running" || pr.state.Status == "starting" {
		pr.state.mu.Unlock()
		return nil
	}
	pr.state.Status = "starting"
	pr.state.intentionalStop = false
	pr.state.LastError = ""
	pr.state.Restarts = 0
	pr.state.PublicURL = ""
	pr.state.TunnelError = ""
	pr.state.OneShot = oneShot
	pr.state.ExitCode = 0
	pr.state.everHealthy = false
	pr.state.timedOut = false
	if oneShot {
		pr.state.TunnelStatus = "mati"
		pr.state.Port = 0
	} else {
		pr.state.TunnelStatus = r.tunnelWaitingStatus()
	}
	pr.state.generation++
	gen := pr.state.generation
	pr.state.mu.Unlock()

	err := r.startOnce(p, pr, gen, oneShot)
	if err != nil {
		pr.state.mu.Lock()
		// Diagnosis CLI dari preflight = status khusus, bukan Error.
		if p.Kind == "cli" || isCLIDiagnosis(err.Error()) {
			pr.state.Status = "cli"
			pr.state.TunnelStatus = "mati"
		} else {
			pr.state.Status = "error"
			// Publik bukan "gagal" — proyeknya yang belum jalan.
			if oneShot {
				pr.state.TunnelStatus = "mati"
			} else {
				pr.state.TunnelStatus = r.tunnelWaitingStatus()
			}
		}
		pr.state.LastError = err.Error()
		pr.state.Health = "-"
		pr.state.TunnelError = ""
		pr.state.PublicURL = ""
		pr.state.mu.Unlock()
		pr.logs.add("Gagal start: %s", err.Error())
		return err
	}
	return nil
}

func isCLIDiagnosis(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "ini program terminal") || strings.Contains(low, "program terminal (cli)")
}

func (r *runner) startOnce(p Project, pr *projectRuntime, gen int, oneShot bool) error {
	// Proxy: aplikasi sudah jalan sendiri, kita hanya memantau portnya.
	if p.Kind == "proxy" {
		if !portListening(p.InternalPort) {
			return fmt.Errorf("Aplikasi proxy belum jalan di port %d — nyalakan aplikasinya dulu, lalu Start lagi.", p.InternalPort)
		}
		pr.state.mu.Lock()
		pr.state.Status = "running"
		pr.state.Port = p.InternalPort
		pr.state.StartedAt = time.Now()
		pr.state.Health = "sehat"
		pr.state.everHealthy = true
		pr.state.mu.Unlock()
		pr.logs.add("Proxy aktif ke aplikasi di port %d", p.InternalPort)
		r.maybeStartTunnel(p, pr, gen)
		return nil
	}
	if !dirExists(p.RootPath) {
		return fmt.Errorf("Folder proyek tidak ditemukan: %s — periksa kembali path-nya di Edit (folder mungkin dipindah/diganti nama).", p.RootPath)
	}
	port, moved := 0, false
	if !oneShot {
		port, moved = allocatePort(p.InternalPort)
		if port == 0 {
			return fmt.Errorf("Tidak ada port bebas di PC ini. Tutup beberapa aplikasi server lain, lalu Start lagi.")
		}
	}
	pr.state.mu.Lock()
	pr.state.Port = port
	pr.state.PortMoved = moved
	pr.state.mu.Unlock()
	if moved {
		pr.logs.add("Port %d sedang dipakai aplikasi lain — dipindah otomatis ke port %d", p.InternalPort, port)
	}

	if p.Kind == "static" {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return fmt.Errorf("Gagal membuka port %d: %v — port mungkin dipakai aplikasi lain.", port, err)
		}
		srv := &http.Server{Handler: staticHandler(p.RootPath, p.SPA)}
		pr.state.mu.Lock()
		pr.state.staticSrv = srv
		pr.state.Status = "running"
		pr.state.StartedAt = time.Now()
		pr.state.Health = "sehat"
		pr.state.everHealthy = true
		pr.state.PID = os.Getpid()
		pr.state.mu.Unlock()
		go func() { _ = srv.Serve(ln) }()
		pr.logs.add("Website statis jalan di http://127.0.0.1:%d (folder %s)", port, p.RootPath)
		r.maybeStartTunnel(p, pr, gen)
		return nil
	}

	if p.Kind == "laravel" && clearStaleViteHot(p.RootPath) {
		pr.logs.add("public/hot basi dihapus (Vite dev tidak jalan) — memakai aset hasil build")
	}

	// Preflight: entry, interpreter, modul, file perintah, tool PATH.
	plan, err := resolveStart(p, port)
	if oneShot {
		plan.OneShot = true
	}
	for _, note := range plan.Notes {
		pr.logs.add("%s", note)
	}
	if plan.Detail != "" {
		pr.state.mu.Lock()
		pr.state.Detail = plan.Detail
		pr.state.mu.Unlock()
	}
	if err != nil {
		return err
	}

	var cmd *exec.Cmd
	if len(plan.Argv) > 0 {
		// Exec langsung tanpa shell: path folder ber-spasi aman.
		cmd = exec.Command(plan.Argv[0], plan.Argv[1:]...)
		prepareCmd(cmd)
	} else {
		cmd = shellCommand(plan.Shell)
	}
	cmd.Dir = plan.WorkDir
	if cmd.Dir == "" {
		cmd.Dir = p.RootPath
	}
	pythonPath := p.RootPath
	if old := os.Getenv("PYTHONPATH"); old != "" {
		pythonPath += string(os.PathListSeparator) + old
	}
	// Stdin tertutup (null device): program CLI yang menunggu
	// input() langsung EOF, tidak menggantung.
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(),
		"HOST=127.0.0.1",
		"PYTHONPATH="+pythonPath,
		"PYTHONUNBUFFERED=1",
		"WAHIDHOST_PROJECT="+p.Name,
	)
	if port > 0 {
		cmd.Env = append(cmd.Env, fmt.Sprintf("PORT=%d", port))
	}
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		diag, _ := diagnoseLog([]string{err.Error()}, p)
		if diag != "" {
			return fmt.Errorf("%s", diag)
		}
		return fmt.Errorf("Gagal menjalankan perintah %q: %v — periksa perintah start di Edit.", plan.Display, err)
	}
	pr.state.mu.Lock()
	pr.state.cmdPid = cmd.Process.Pid
	pr.state.PID = cmd.Process.Pid
	pr.state.StartedAt = time.Now()
	pr.state.mu.Unlock()
	startedAt := time.Now()
	pr.state.mu.Lock()
	pr.state.StartedAt = startedAt
	pr.state.mu.Unlock()
	if oneShot {
		pr.logs.add("Menjalankan sekali: %s (stdin tertutup, tanpa tunnel, batas %s)", plan.Display, oneShotTimeout)
	} else {
		pr.logs.add("Menjalankan: %s", plan.Display)
	}
	pr.logs.add("Folder kerja: %s", cmd.Dir)
	if port > 0 {
		pr.logs.add("Port internal: %d (env PORT diteruskan)", port)
	}
	go pipeLogs(stdout, pr.logs, "")
	go pipeLogs(stderr, pr.logs, "")
	go r.monitor(p, pr, gen, cmd, oneShot, startedAt)
	if oneShot {
		pid := cmd.Process.Pid
		go func() {
			time.Sleep(oneShotTimeout)
			pr.state.mu.Lock()
			alive := pr.state.generation == gen && pr.state.cmdPid == pid && !pr.state.intentionalStop
			if alive {
				pr.state.timedOut = true
			}
			pr.state.mu.Unlock()
			if alive {
				pr.logs.add("Batas waktu sekali-jalan (%s) tercapai — proses dihentikan agar tidak menggantung.", oneShotTimeout)
				killTree(pid)
			}
		}()
	} else {
		go r.healthLoop(p, pr, gen, port)
	}
	// Anggap running setelah proses hidup; health loop memperbarui status sehat.
	pr.state.mu.Lock()
	if pr.state.generation == gen && !pr.state.intentionalStop {
		pr.state.Status = "running"
	}
	pr.state.mu.Unlock()
	if !oneShot {
		// Tunnel hanya setelah proyek benar-benar listening/sehat.
		r.waitHealthyThenTunnel(p, pr, gen, port)
	}
	return nil
}

func pipeLogs(rd io.Reader, logs *logBuffer, prefix string) {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		logs.add("%s%s", prefix, sc.Text())
	}
}

// monitor menunggu proses selesai; crash tak terduga di-restart dengan
// backoff — kecuali diagnosis fatal (salah file/modul/sintaks/CLI),
// yang langsung berhenti dengan penjelasan, tidak berputar 5 kali.
// Proses sekali-jalan (script/CLI) tidak pernah di-restart/tunnel.
func (r *runner) monitor(p Project, pr *projectRuntime, gen int, cmd interface{ Wait() error }, oneShot bool, startedAt time.Time) {
	err := cmd.Wait()
	// Beri pipe log waktu menguras baris terakhir untuk diagnosis.
	time.Sleep(250 * time.Millisecond)
	diagnosis, fatal := diagnoseLog(pr.logs.all(), p)
	exitCode := 0
	if err != nil {
		exitCode = 1
		if ee, ok := err.(interface{ ExitCode() int }); ok {
			exitCode = ee.ExitCode()
		}
	}

	pr.state.mu.Lock()
	if pr.state.generation != gen {
		pr.state.mu.Unlock()
		return
	}
	intentional := pr.state.intentionalStop
	everHealthy := pr.state.everHealthy
	timedOut := pr.state.timedOut
	pr.state.cmdPid = 0
	pr.state.PID = 0
	pr.state.ExitCode = exitCode
	if intentional {
		pr.state.Status = "stopped"
		pr.state.Health = "-"
		pr.state.mu.Unlock()
		pr.logs.add("Proyek dihentikan")
		return
	}
	tunnelPid := pr.state.tunnelPid
	pr.state.tunnelPid = 0
	pr.state.PublicURL = ""
	pr.state.TunnelError = ""
	pr.state.Health = "-"

	quickDeath := time.Since(startedAt) < 20*time.Second && !everHealthy
	if timedOut {
		diagnosis = fmt.Sprintf("Proses sekali-jalan dihentikan karena melewati batas %s — kemungkinan program menunggu ketikan terminal atau memang berjalan lama. Output terakhir ada di log.", oneShotTimeout)
		fatal = true
	} else if diagnosis == "" && err == nil && (oneShot || quickDeath) {
		// Selesai bersih tanpa pernah listening = script sekali jalan.
		pr.state.Status = "done"
		pr.state.TunnelStatus = "mati"
		pr.state.LastError = "Selesai (exit 0) — output program ada di log."
		pr.state.mu.Unlock()
		if tunnelPid > 0 {
			killTree(tunnelPid)
		}
		pr.logs.add("Selesai (exit 0)")
		return
	} else if diagnosis == "" && err != nil && quickDeath && !oneShot {
		// Jaring pengaman: mati cepat tanpa pernah membuka port
		// kemungkinan besar program terminal/script, bukan server.
		diagnosis = "Proses berhenti cepat sebelum membuka port — kemungkinan ini program terminal (CLI) atau script sekali jalan, bukan server web, jadi tidak bisa diberi URL LAN/publik/tunnel. " +
			"Periksa log untuk prompt/error terakhirnya. Untuk dihosting, buat versi web-nya, lalu tambahkan folder versi web itu sebagai proyek baru."
		fatal = true
	}

	if oneShot {
		pr.state.TunnelStatus = "mati"
		if isCLIDiagnosis(diagnosis) || p.Kind == "cli" {
			pr.state.Status = "cli"
		} else {
			pr.state.Status = "error"
		}
		if diagnosis != "" {
			pr.state.LastError = diagnosis
		} else {
			pr.state.LastError = fmt.Sprintf("Script selesai dengan error (exit %d). Lihat log di bawah / tombol Salin Log untuk detailnya.", exitCode)
		}
		pr.state.mu.Unlock()
		if tunnelPid > 0 {
			killTree(tunnelPid)
		}
		pr.logs.add("Proses sekali-jalan selesai (exit %d)", exitCode)
		if diagnosis != "" {
			pr.logs.add("Diagnosis: %s", diagnosis)
		}
		return
	}

	pr.state.TunnelStatus = r.tunnelWaitingStatus()
	if isCLIDiagnosis(diagnosis) {
		pr.state.Status = "cli"
		pr.state.TunnelStatus = "mati"
	} else {
		pr.state.Status = "error"
	}
	if diagnosis != "" {
		pr.state.LastError = diagnosis
	} else if err != nil {
		pr.state.LastError = fmt.Sprintf("Proses berhenti tak terduga (%v). Lihat log di bawah / tombol Salin Log untuk detailnya.", err)
	} else {
		pr.state.LastError = "Proses berhenti sendiri tanpa pesan error. Lihat log untuk detailnya."
	}
	if fatal {
		pr.state.mu.Unlock()
		if tunnelPid > 0 {
			killTree(tunnelPid)
		}
		pr.logs.add("Proses berhenti (%v)", err)
		pr.logs.add("Diagnosis: %s", diagnosis)
		pr.logs.add("Auto-restart tidak dilakukan karena penyebabnya harus diperbaiki dulu.")
		return
	}
	pr.state.Restarts++
	restarts := pr.state.Restarts
	pr.state.mu.Unlock()
	if tunnelPid > 0 {
		killTree(tunnelPid) // tunnel proyek mati ikut dimatikan
	}
	pr.logs.add("Proses berhenti tak terduga (%v)", err)
	if restarts > 5 {
		pr.logs.add("Auto-restart berhenti setelah 5 kali percobaan. Periksa log lalu nyalakan manual.")
		return
	}
	backoff := time.Duration(1<<uint(restarts)) * time.Second // 2,4,8,16,32
	if backoff > 30*time.Second {
		backoff = 30 * time.Second
	}
	pr.logs.add("Auto-restart ke-%d dalam %s…", restarts, backoff)
	time.Sleep(backoff)
	pr.state.mu.Lock()
	stillWanted := pr.state.generation == gen && !pr.state.intentionalStop
	if stillWanted {
		pr.state.Status = "starting"
	}
	pr.state.mu.Unlock()
	if !stillWanted {
		return
	}
	if err := r.startOnce(p, pr, gen, false); err != nil {
		pr.state.mu.Lock()
		if isCLIDiagnosis(err.Error()) {
			pr.state.Status = "cli"
			pr.state.TunnelStatus = "mati"
		} else {
			pr.state.Status = "error"
			pr.state.TunnelStatus = r.tunnelWaitingStatus()
		}
		pr.state.LastError = err.Error()
		pr.state.TunnelError = ""
		pr.state.mu.Unlock()
		pr.logs.add("Auto-restart gagal: %s", err.Error())
	}
}

func (r *runner) healthLoop(p Project, pr *projectRuntime, gen int, port int) {
	client := &http.Client{Timeout: 2 * time.Second}
	for i := 0; i < 3600; i++ {
		pr.state.mu.Lock()
		alive := pr.state.generation == gen && !pr.state.intentionalStop && pr.state.Status != "stopped" && pr.state.Status != "error" && pr.state.Status != "cli" && pr.state.Status != "done"
		pr.state.mu.Unlock()
		if !alive {
			return
		}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		pr.state.mu.Lock()
		if err == nil {
			resp.Body.Close()
			pr.state.Health = "sehat"
			pr.state.everHealthy = true
		} else if pr.state.Health != "sehat" {
			pr.state.Health = "belum"
		} else {
			pr.state.Health = "gagal"
		}
		pr.state.mu.Unlock()
		time.Sleep(5 * time.Second)
	}
}

func (r *runner) stop(id string) {
	pr := r.get(id)
	pr.state.mu.Lock()
	pr.state.intentionalStop = true
	pr.state.generation++
	srv := pr.state.staticSrv
	pid := pr.state.cmdPid
	tunnelPid := pr.state.tunnelPid
	pr.state.staticSrv = nil
	pr.state.cmdPid = 0
	pr.state.tunnelPid = 0
	pr.state.Status = "stopped"
	pr.state.Health = "-"
	pr.state.PublicURL = ""
	pr.state.TunnelStatus = "mati"
	pr.state.TunnelError = ""
	pr.state.PID = 0
	pr.state.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	if tunnelPid > 0 {
		killTree(tunnelPid) // hanya tunnel milik proyek ini
	}
	if pid > 0 {
		killTree(pid) // hanya proses milik proyek ini
	}
	pr.logs.add("Proyek dimatikan")
}

func (r *runner) restart(p Project) error {
	r.stop(p.ID)
	time.Sleep(300 * time.Millisecond)
	return r.start(p)
}

func (r *runner) startAll(projects []Project) {
	for _, p := range projects {
		go func(p Project) { _ = r.start(p) }(p)
	}
}

func (r *runner) stopAll(projects []Project) {
	for _, p := range projects {
		r.stop(p.ID)
	}
}

// installDeps menjalankan install dependensi atas klik pengguna,
// dengan log live di log proyek. Tidak pernah otomatis.
func (r *runner) installDeps(p Project) error {
	pr := r.get(p.ID)
	pr.state.mu.Lock()
	if pr.state.Installing {
		pr.state.mu.Unlock()
		return fmt.Errorf("Install dependensi sedang berjalan untuk proyek ini — tunggu sampai selesai (lihat log).")
	}
	pr.state.mu.Unlock()

	plan, err := depsPlanFor(p)
	if err != nil {
		return err
	}
	pr.state.mu.Lock()
	pr.state.Installing = true
	pr.state.InstallStatus = "Menginstall dependensi…"
	pr.state.mu.Unlock()

	go func() {
		defer func() {
			pr.state.mu.Lock()
			pr.state.Installing = false
			pr.state.mu.Unlock()
		}()
		pr.logs.add("[dependensi] Menjalankan: %s", plan.Display)
		var cmd *exec.Cmd
		if len(plan.Argv) > 0 {
			cmd = exec.Command(plan.Argv[0], plan.Argv[1:]...)
			prepareCmd(cmd)
		} else {
			cmd = shellCommand(plan.Shell)
		}
		cmd.Dir = plan.WorkDir
		cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1", "PIP_DISABLE_PIP_VERSION_CHECK=1")
		stdout, _ := cmd.StdoutPipe()
		stderr, _ := cmd.StderrPipe()
		if err := cmd.Start(); err != nil {
			pr.state.mu.Lock()
			pr.state.InstallStatus = "Install dependensi gagal: " + err.Error()
			pr.state.mu.Unlock()
			pr.logs.add("[dependensi] Gagal jalan: %v", err)
			return
		}
		go pipeLogs(stdout, pr.logs, "[dependensi] ")
		go pipeLogs(stderr, pr.logs, "[dependensi] ")
		err := cmd.Wait()
		time.Sleep(200 * time.Millisecond)
		pr.state.mu.Lock()
		if err == nil {
			pr.state.InstallStatus = "Dependensi terinstall ✓ — sekarang klik Start."
			// Diagnosis lama soal modul belum terinstall tidak relevan lagi.
			if pr.state.Status == "error" {
				pr.state.LastError = "Dependensi baru terinstall — klik Start untuk mencoba lagi."
			}
			pr.state.mu.Unlock()
			pr.logs.add("[dependensi] Selesai ✓ Dependensi terinstall. Klik Start untuk menjalankan proyek.")
		} else {
			diag, _ := diagnoseLog(pr.logs.all(), p)
			if diag == "" {
				diag = fmt.Sprintf("Install dependensi gagal (%v). Lihat log di atas untuk penyebabnya (internet, nama paket, atau versi Python).", err)
			}
			pr.state.InstallStatus = diag
			pr.state.mu.Unlock()
			pr.logs.add("[dependensi] Gagal: %s", diag)
		}
	}()
	return nil
}
