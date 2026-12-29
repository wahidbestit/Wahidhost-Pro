package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// startPlan adalah hasil resolusi + preflight perintah start.
// Argv terisi = exec langsung tanpa shell (path ber-spasi aman);
// Shell terisi = perintah bebas pengguna lewat cmd/sh.
type startPlan struct {
	Argv        []string
	Shell       string
	Display     string
	WorkDir     string
	Notes       []string
	Detail      string // info interpreter/entry untuk kartu proyek
	Entry       string
	OneShot     bool // script/CLI: jalan sekali sampai selesai, tanpa port/tunnel
	Interactive bool
}

var (
	oldDefaultPyRe  = regexp.MustCompile(`(?i)^(python|python3|py(\s+-3)?)\s+(app|main|server|wsgi)\.py$`)
	oldDefaultUviRe = regexp.MustCompile(`(?i)^(python|python3|py(\s+-3)?)\s+-m\s+uvicorn\s+(main|app):app\b`)
)

// resolveStart menyusun perintah start + preflight. Error yang
// dikembalikan adalah diagnosis Bahasa Indonesia siap tampil,
// bukan "exit status 2" mentah.
func resolveStart(p Project, port int) (startPlan, error) {
	if !dirExists(p.RootPath) {
		return startPlan{}, fmt.Errorf("Folder proyek tidak ditemukan: %s — periksa kembali path-nya di Edit (folder mungkin dipindah/diganti nama).", p.RootPath)
	}
	cmd := strings.TrimSpace(p.Command)
	if cmd != "" {
		// Sembuhkan perintah default lama (mis. `python app.py` dari
		// deteksi v3.0.1) bila proyeknya Python: ganti dengan deteksi
		// entry yang benar. Perintah manual lain dihormati apa adanya.
		if (p.Kind == "flask" || p.Kind == "fastapi" || p.Kind == "django") &&
			(oldDefaultPyRe.MatchString(cmd) || oldDefaultUviRe.MatchString(cmd)) {
			plan, err := autoStartPlan(p, port, true)
			if err != nil {
				return plan, err
			}
			plan.Notes = append([]string{
				fmt.Sprintf("Perintah lama %q diganti otomatis dengan deteksi entry yang benar.", cmd),
			}, plan.Notes...)
			return plan, nil
		}
		return shellStartPlan(p, cmd, port)
	}
	return autoStartPlan(p, port, true)
}

// autoStartPlan: perintah kosong = otomatis dari jenis proyek.
func autoStartPlan(p Project, port int, preflight bool) (startPlan, error) {
	kind := p.Kind
	var det Detection
	if kind == "" || kind == "custom" {
		det = detectProject(p.RootPath)
		kind = det.Kind
	}
	portStr := strconv.Itoa(port)
	switch kind {
	case "cli", "script":
		return oneShotStartPlan(p, kind, preflight)
	case "flask", "fastapi", "django":
		return pythonStartPlan(p, kind, port, preflight)
	case "php":
		argv := []string{"php", "-S", "127.0.0.1:" + portStr, "-t", "."}
		if fileExists(filepath.Join(p.RootPath, "public", "index.php")) {
			argv[4] = "public"
		}
		if preflight {
			if err := checkTool("php"); err != nil {
				return startPlan{}, err
			}
		}
		return startPlan{Argv: argv, Display: joinArgvDisplay(argv), WorkDir: p.RootPath}, nil
	case "laravel":
		argv := []string{"php", "artisan", "serve", "--host=127.0.0.1", "--port", portStr}
		if preflight {
			if err := checkTool("php"); err != nil {
				return startPlan{}, err
			}
		}
		plan := startPlan{Argv: argv, Display: joinArgvDisplay(argv), WorkDir: p.RootPath}
		if !fileExists(filepath.Join(p.RootPath, "vendor", "autoload.php")) {
			plan.Notes = append(plan.Notes, "Folder vendor/ belum ada — klik Install Dependensi (composer install) bila Laravel gagal jalan.")
		}
		return plan, nil
	case "go":
		if preflight {
			if err := checkTool("go"); err != nil {
				return startPlan{}, err
			}
		}
		argv := []string{"go", "run", "."}
		flags := scanGoStartFlags(p.RootPath)
		if flags.port {
			argv = append(argv, "--port="+portStr)
			if flags.host {
				argv = append(argv, "--host=127.0.0.1")
			}
			if flags.noBrowser {
				argv = append(argv, "--no-browser")
			}
		}
		return startPlan{Argv: argv, Display: joinArgvDisplay(argv), WorkDir: p.RootPath}, nil
	case "node":
		if preflight {
			if err := checkTool("npm"); err != nil {
				return startPlan{}, err
			}
		}
		if det.Command == "" {
			det = detectProject(p.RootPath)
		}
		shell := strings.ReplaceAll(det.Command, "{port}", portStr)
		if shell == "" {
			shell = "npm run start"
		}
		plan := startPlan{Shell: shell, Display: shell, WorkDir: p.RootPath}
		if !dirExists(filepath.Join(p.RootPath, "node_modules")) {
			plan.Notes = append(plan.Notes, "Folder node_modules belum ada — klik Install Dependensi (npm install) bila aplikasi gagal jalan.")
		}
		return plan, nil
	default:
		if det.Command != "" {
			shell := strings.ReplaceAll(det.Command, "{port}", portStr)
			return shellStartPlan(p, shell, port)
		}
		return startPlan{}, fmt.Errorf("Jenis proyek tidak dikenali otomatis di folder ini. Isi perintah start manual di Edit (pakai {port} untuk port otomatis), atau pilih jenis proyek yang benar.")
	}
}

// oneShotStartPlan menyusun perintah Jalankan Sekali / script:
// tanpa port, tanpa tunnel, stdin tertutup oleh runner.
func oneShotStartPlan(p Project, kind string, preflight bool) (startPlan, error) {
	det := detectProject(p.RootPath)
	// Entry Python: exec langsung interpreter (venv) + file.
	if strings.HasSuffix(strings.ToLower(det.Entry), ".py") {
		files := scanPythonFiles(p.RootPath)
		var entry pyEntry
		found := false
		for _, f := range files {
			if f.Rel == det.Entry {
				entry, found = f, true
				break
			}
		}
		if found {
			interp, ok := findPythonInterpreter(p.RootPath, entry.Dir)
			if !ok {
				return startPlan{}, fmt.Errorf("Python tidak ditemukan di PC ini. Install Python dari python.org dan centang \"Add python.exe to PATH\" saat instalasi, lalu coba lagi.")
			}
			argv := append(append([]string{}, interp.Argv...), entry.File)
			plan := startPlan{
				Argv: argv, Display: joinArgvDisplay(argv),
				WorkDir: filepath.Join(p.RootPath, entry.Dir),
				Entry:   entry.Rel, OneShot: true, Interactive: kind == "cli",
				Detail: "Python: " + interp.Display + " · file utama: " + entry.Rel,
			}
			if det.Warning != "" {
				plan.Notes = append(plan.Notes, det.Warning)
			}
			return plan, nil
		}
	}
	if det.Command == "" {
		return startPlan{}, fmt.Errorf("File utama program terminal/script tidak ditemukan di folder proyek. Periksa foldernya di Edit.")
	}
	plan, err := shellStartPlan(p, det.Command, 0)
	plan.OneShot = true
	plan.Interactive = kind == "cli"
	plan.Entry = det.Entry
	if det.Entry != "" {
		plan.Detail = "File utama: " + det.Entry
	}
	if det.Warning != "" {
		plan.Notes = append([]string{det.Warning}, plan.Notes...)
	}
	if preflight && err != nil {
		return plan, err
	}
	return plan, nil
}

// pythonStartPlan: deteksi entry + venv + interpreter + cek modul.
func pythonStartPlan(p Project, framework string, port int, preflight bool) (startPlan, error) {
	files := scanPythonFiles(p.RootPath)
	entry, ok := bestPythonEntry(files, framework)
	if !ok {
		// Framework lain yang ketemu? Pakai itu (jenis tersimpan bisa keliru).
		for _, other := range []string{"flask", "fastapi", "django"} {
			if other == framework {
				continue
			}
			if e, found := bestPythonEntry(files, other); found {
				entry, framework, ok = e, other, true
				break
			}
		}
	}
	if !ok {
		// Server Python generik berpola web (bottle/http.server):
		// jalankan file itu langsung. Entry CLI/script tidak di sini.
		for _, f := range files {
			if f.Framework == "generic" && f.Web && f.Score > 0 {
				entry, framework, ok = f, "generic", true
				break
			}
		}
	}
	if !ok {
		// Entry-nya program terminal? Diagnosis CLI yang jelas,
		// bukan "file utama Flask tidak ditemukan" (kasus Suara Ku).
		if e, found := bestInteractivePythonEntry(files); found {
			interp, interpFound := findPythonInterpreter(p.RootPath, e.Dir)
			plan := startPlan{Entry: e.Rel, OneShot: true, Interactive: true,
				WorkDir: filepath.Join(p.RootPath, e.Dir)}
			if interpFound {
				plan.Detail = "Python: " + interp.Display + " · file utama: " + e.Rel
			}
			return plan, fmt.Errorf("%s", cliWarning(e.Rel, e.InteractiveEvidence))
		}
		if e, found := bestScriptPythonEntry(files, fileExists(filepath.Join(p.RootPath, "requirements.txt"))); found {
			return startPlan{Entry: e.Rel, OneShot: true},
				fmt.Errorf("%s Jenis proyek akan diperbarui menjadi Script Sekali Jalan — klik Start lagi untuk menjalankannya sekali.", scriptNote(e.Rel))
		}
		label := kindLabel(framework)
		if len(files) == 0 {
			return startPlan{}, fmt.Errorf("Tidak ada file .py di folder proyek %s. Periksa foldernya di Edit — mungkin folder yang dipilih kurang tepat (file aplikasi ada di subfolder lain).", p.RootPath)
		}
		return startPlan{}, fmt.Errorf("File utama %s tidak ditemukan di folder proyek (tidak ada file .py yang berisi %s). File .py yang ada: %s. Bila salah satunya aplikasi Anda, isi perintah start manual di Edit, mis. python %s.",
			label, frameworkPattern(framework), pyFileNames(files, 8), files[0].Rel)
	}

	interp, found := findPythonInterpreter(p.RootPath, entry.Dir)
	if !found {
		return startPlan{}, fmt.Errorf("Python tidak ditemukan di PC ini. Install Python dari python.org dan centang \"Add python.exe to PATH\" saat instalasi, lalu Start lagi. Bila proyek punya folder .venv, pastikan .venv\\Scripts\\python.exe ada.")
	}
	plan := startPlan{
		WorkDir: filepath.Join(p.RootPath, entry.Dir),
		Entry:   entry.Rel,
		Detail:  "Python: " + interp.Display + " · file utama: " + entry.Rel,
	}
	if entry.Dir != "." {
		plan.Notes = append(plan.Notes, "File utama ada di subfolder "+entry.Dir+"/ — dijalankan dari folder itu.")
	}
	if interp.Venv {
		plan.Notes = append(plan.Notes, "Memakai Python dari venv proyek: "+interp.Display)
	}
	if interp.Stub {
		plan.Notes = append(plan.Notes, "Hanya alias Python Microsoft Store yang ketemu — bila gagal, install Python dari python.org (centang Add to PATH) atau matikan alias di Settings → Apps → Advanced app settings → App execution aliases.")
	}

	portStr := strconv.Itoa(port)
	var modules []string
	switch framework {
	case "flask":
		argv, note := flaskArgv(interp, entry, portStr)
		plan.Argv = argv
		if note != "" {
			plan.Notes = append(plan.Notes, note)
		} else {
			plan.Notes = append(plan.Notes, "Flask dijalankan lewat flask CLI agar port pasti "+portStr+".")
		}
		modules = []string{"flask"}
	case "fastapi":
		plan.Argv = fastapiArgv(interp, entry, portStr)
		modules = []string{"uvicorn", "fastapi"}
	case "django":
		plan.Argv = append(append([]string{}, interp.Argv...),
			"manage.py", "runserver", "127.0.0.1:"+portStr)
		modules = []string{"django"}
	default: // generic
		plan.Argv = append(append([]string{}, interp.Argv...), entry.File)
		plan.Notes = append(plan.Notes, "Pola framework tidak terdeteksi — file dijalankan langsung; pastikan membaca env PORT.")
	}
	plan.Display = joinArgvDisplay(plan.Argv)

	if preflight {
		if err := checkPythonModules(interp, plan.WorkDir, p.RootPath, modules); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

func frameworkPattern(framework string) string {
	switch framework {
	case "flask":
		return "Flask(...)"
	case "fastapi":
		return "FastAPI(...)"
	case "django":
		return "manage.py Django"
	}
	return "aplikasi"
}

// checkPythonModules memastikan modul framework bisa diimpor sebelum
// Start, agar kegagalan langsung jadi diagnosis (bukan crash loop).
func checkPythonModules(interp pyInterpreter, workDir, root string, modules []string) error {
	if len(modules) == 0 || os.Getenv("WAHIDHOST_SKIP_IMPORT_CHECK") == "1" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	argv := append(append([]string{}, interp.Argv...), "-c", "import "+strings.Join(modules, ", "))
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "PYTHONPATH="+root)
	prepareCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	text := string(out)
	if m := moduleNotFoundRe.FindStringSubmatch(text); m != nil {
		return fmt.Errorf("Modul %q belum terinstall di Python proyek ini. Klik tombol Install Dependensi di kartu proyek, lalu Start lagi.", m[1])
	}
	if interp.Stub {
		return fmt.Errorf("Python yang ketemu hanya alias Microsoft Store dan tidak bisa menjalankan proyek. Install Python dari python.org (centang \"Add python.exe to PATH\"), atau matikan alias python.exe di Settings → Apps → Advanced app settings → App execution aliases, lalu Start lagi.")
	}
	last := lastNonEmptyLine(text)
	if last == "" {
		last = err.Error()
	}
	return fmt.Errorf("Python gagal memuat modul %s: %s — klik Install Dependensi, atau periksa log.", strings.Join(modules, ", "), last)
}

// shellStartPlan: perintah manual pengguna + preflight file/tool.
func shellStartPlan(p Project, cmd string, port int) (startPlan, error) {
	shell := strings.ReplaceAll(cmd, "{port}", strconv.Itoa(port))
	shell = strings.ReplaceAll(shell, "{host}", "127.0.0.1")
	plan := startPlan{Shell: shell, Display: shell, WorkDir: p.RootPath}
	if err := preflightShellCommand(p, shell); err != nil {
		return plan, err
	}
	return plan, nil
}

// splitCommandTokens memecah perintah menghormati kutip ganda/tunggal.
func splitCommandTokens(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func preflightShellCommand(p Project, shell string) error {
	tokens := splitCommandTokens(shell)
	if len(tokens) == 0 {
		return fmt.Errorf("Perintah start kosong. Kosongkan sekalian agar otomatis, atau isi perintah yang benar di Edit.")
	}
	first := tokens[0]
	// Token pertama berupa path (mis. .venv\Scripts\python.exe):
	// pastikan file-nya ada relatif folder proyek.
	if strings.ContainsAny(first, `/\`) {
		candidate := first
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(p.RootPath, filepath.FromSlash(strings.ReplaceAll(first, `\`, "/")))
		}
		if !fileExists(candidate) {
			return fmt.Errorf("File program %q tidak ditemukan (dicari di %s). Periksa perintah start di Edit — bila itu python venv, pastikan folder .venv memang ada di proyek.", first, candidate)
		}
	}
	// File .py yang disebut perintah harus ada (dicek sebelum tool PATH
	// agar diagnosisnya spesifik: file hilang, bukan python hilang).
	for _, tok := range tokens[1:] {
		if strings.HasSuffix(strings.ToLower(tok), ".py") && !strings.HasPrefix(tok, "-") {
			candidate := tok
			if !filepath.IsAbs(candidate) {
				candidate = filepath.Join(p.RootPath, filepath.FromSlash(strings.ReplaceAll(tok, `\`, "/")))
			}
			if !fileExists(candidate) {
				files := scanPythonFiles(p.RootPath)
				hint := ""
				if len(files) > 0 {
					hint = " File .py yang ada: " + pyFileNames(files, 8) + "."
				}
				return fmt.Errorf("File utama %q tidak ditemukan di folder proyek.%s Perbaiki perintah start di Edit, atau kosongkan perintahnya agar terdeteksi otomatis.", tok, hint)
			}
		}
	}
	if !strings.ContainsAny(first, `/\`) {
		if err := checkTool(first); err != nil {
			return err
		}
	}
	// --app modul (flask CLI) / modul:app (uvicorn) harus ada file-nya.
	for i, tok := range tokens {
		var ref string
		if tok == "--app" && i+1 < len(tokens) {
			ref = tokens[i+1]
		} else if strings.HasPrefix(tok, "--app=") {
			ref = strings.TrimPrefix(tok, "--app=")
		}
		if ref == "" {
			continue
		}
		module := strings.SplitN(ref, ":", 2)[0]
		modPath := filepath.Join(p.RootPath, filepath.FromSlash(strings.ReplaceAll(module, ".", "/")))
		if !fileExists(modPath+".py") && !fileExists(filepath.Join(modPath, "__init__.py")) {
			files := scanPythonFiles(p.RootPath)
			hint := ""
			if len(files) > 0 {
				hint = " File .py yang ada: " + pyFileNames(files, 8) + "."
			}
			return fmt.Errorf("Modul Flask %q tidak ditemukan (file %s.py tidak ada di folder proyek).%s Perbaiki --app di perintah start, atau kosongkan perintahnya agar terdeteksi otomatis.", module, module, hint)
		}
	}
	return nil
}

// checkTool memastikan program ada di PATH dengan diagnosis ramah.
func checkTool(name string) error {
	base := strings.ToLower(filepath.Base(name))
	base = strings.TrimSuffix(base, ".exe")
	if _, err := exec.LookPath(name); err == nil {
		// Stub Store untuk python ditangani khusus di jalur Python;
		// di sini cukup lolos.
		return nil
	}
	switch base {
	case "python", "python3", "py":
		return fmt.Errorf("Python tidak ditemukan di PATH. Install Python dari python.org dan centang \"Add python.exe to PATH\" saat instalasi, lalu Start lagi.")
	case "php":
		return fmt.Errorf("PHP tidak ditemukan di PATH. Install PHP (mis. dari php.net / XAMPP / Laragon) dan pastikan php.exe ada di PATH, lalu Start lagi.")
	case "node", "npm", "npx":
		return fmt.Errorf("Node.js/npm tidak ditemukan di PATH. Install Node.js LTS dari nodejs.org, lalu Start lagi.")
	case "go":
		return fmt.Errorf("Go tidak ditemukan di PATH. Install Go dari go.dev, lalu Start lagi.")
	case "composer":
		return fmt.Errorf("Composer tidak ditemukan di PATH. Install Composer dari getcomposer.org, lalu coba lagi.")
	default:
		return fmt.Errorf("Program %q tidak ditemukan di PATH. Periksa perintah start di Edit, atau install programnya dulu.", name)
	}
}

// ---------- diagnosis dari log proses ----------

var (
	moduleNotFoundRe = regexp.MustCompile(`ModuleNotFoundError: No module named '([^']+)'`)
	cantOpenFileRe   = regexp.MustCompile(`can't open file '([^']+)'`)
	notRecognizedRe  = regexp.MustCompile(`'([^']+)' is not recognized`)
	syntaxErrorRe    = regexp.MustCompile(`(?m)File "([^"]+)", line (\d+)`)
)

// diagnoseLog memetakan log proses menjadi diagnosis Bahasa Indonesia.
// fatal=true berarti auto-restart percuma (salah konfigurasi/dependensi).
func diagnoseLog(lines []string, p Project) (string, bool) {
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	text := strings.Join(lines, "\n")
	lower := strings.ToLower(text)

	if m := cantOpenFileRe.FindStringSubmatch(text); m != nil {
		hint := ""
		if dirExists(p.RootPath) {
			if files := scanPythonFiles(p.RootPath); len(files) > 0 {
				hint = " File .py yang ada: " + pyFileNames(files, 8) + "."
			}
		}
		return fmt.Sprintf("File utama %q tidak ditemukan, jadi Python langsung berhenti.%s Kosongkan perintah start di Edit agar terdeteksi otomatis, lalu Start lagi.", filepath.Base(m[1]), hint), true
	}
	if strings.Contains(text, "EOFError") || strings.Contains(text, "EOF when reading a line") ||
		strings.Contains(lower, "err_use_after_close") || strings.Contains(lower, "readline was closed") {
		return "Ini program terminal (CLI): program menunggu ketikan di terminal (prompt input), tetapi stdin tertutup saat dijalankan sebagai server, jadi langsung berhenti (EOFError). " +
			"Program seperti ini bukan website dan tidak bisa diberi URL LAN/publik/tunnel. Untuk dihosting, buat versi web-nya (mis. halaman form yang memproses teks di server), lalu tambahkan folder versi web itu sebagai proyek baru.", true
	}
	if m := moduleNotFoundRe.FindStringSubmatch(text); m != nil {
		return fmt.Sprintf("Modul %q belum terinstall. Klik tombol Install Dependensi di kartu proyek, lalu Start lagi.", m[1]), true
	}
	if strings.Contains(text, "ImportError: cannot import name") {
		return "Ada impor yang gagal di kode proyek (ImportError). Periksa nama fungsi/variabel yang diimpor — detailnya di log. Auto-restart dihentikan karena ini kesalahan kode/dependensi.", true
	}
	if strings.Contains(lower, "address already in use") ||
		strings.Contains(lower, "eaddrinuse") ||
		strings.Contains(lower, "only one usage of each socket address") ||
		strings.Contains(lower, "port is already in use") ||
		strings.Contains(lower, "already in use by another") {
		return "Port yang dipakai aplikasi sudah digunakan program lain. Tutup aplikasi lain itu, atau kosongkan port internal proyek (isi 0 = otomatis) di Edit, lalu Start lagi. Bila kode proyek memasang port sendiri (app.run(port=...)), samakan/ganti port di kode.", true
	}
	if strings.Contains(text, "SyntaxError") || strings.Contains(text, "IndentationError") {
		loc := ""
		if m := syntaxErrorRe.FindStringSubmatch(text); m != nil {
			loc = fmt.Sprintf(" di %s baris %s", filepath.Base(m[1]), m[2])
		}
		return "Ada kesalahan sintaks Python" + loc + ". Perbaiki kodenya, lalu Start lagi — detailnya di log.", true
	}
	if m := notRecognizedRe.FindStringSubmatch(text); m != nil {
		tool := strings.ToLower(m[1])
		switch {
		case strings.Contains(tool, "python") || tool == "py":
			return "Python tidak ditemukan di PATH. Install Python dari python.org dan centang \"Add python.exe to PATH\" saat instalasi, lalu Start lagi.", true
		case strings.Contains(tool, "npm") || strings.Contains(tool, "node"):
			return "Node.js/npm tidak ditemukan di PATH. Install Node.js LTS dari nodejs.org, lalu Start lagi.", true
		case strings.Contains(tool, "php"):
			return "PHP tidak ditemukan di PATH. Install PHP dan pastikan php.exe ada di PATH, lalu Start lagi.", true
		default:
			return fmt.Sprintf("Program %q tidak ditemukan di PATH. Periksa perintah start di Edit, atau install programnya dulu.", m[1]), true
		}
	}
	if strings.Contains(lower, "command not found") {
		return "Perintah start tidak ditemukan di PATH. Periksa perintah di Edit, atau install programnya dulu (Python/Node/PHP/Go sesuai jenis proyek).", true
	}
	if strings.Contains(lower, "permission denied") || strings.Contains(lower, "access is denied") {
		return "Akses ditolak (permission denied) saat menjalankan proyek. Periksa izin folder/file proyek, atau jalankan WahidHost Pro sebagai Administrator bila memang perlu.", true
	}
	if strings.Contains(lower, "could not import") && (strings.Contains(lower, "flask") || p.Kind == "flask") ||
		strings.Contains(lower, "failed to find flask application") ||
		strings.Contains(lower, "no flask application") {
		return "Flask tidak menemukan variabel aplikasi di file utama. Pastikan ada baris seperti app = Flask(__name__), atau kosongkan perintah start di Edit agar terdeteksi otomatis.", true
	}
	if strings.Contains(lower, "error loading asgi app") {
		return "Uvicorn gagal memuat aplikasi FastAPI (variabel app tidak ketemu / impor gagal). Periksa nama variabel FastAPI di file utama — detailnya di log.", true
	}
	if strings.Contains(lower, "externally-managed-environment") || strings.Contains(lower, "externally managed") {
		return "Python sistem menolak pip install langsung (externally managed). Buat venv di folder proyek (python -m venv .venv), lalu klik Install Dependensi lagi — WahidHost Pro otomatis memakai Python dari .venv itu.", true
	}
	if strings.Contains(lower, "no module named pip") {
		return "pip belum ada di Python ini. Install ulang Python dari python.org (pip ikut terinstall), atau jalankan: python -m ensurepip --upgrade.", true
	}
	return "", false
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			if len(t) > 300 {
				t = t[:300] + "…"
			}
			return t
		}
	}
	return ""
}

// ---------- install dependensi ----------

type depsPlan struct {
	Argv    []string
	Shell   string
	Display string
	WorkDir string
}

// depsInstallable: tombol Install Dependensi relevan untuk proyek ini?
func depsInstallable(p Project) bool {
	switch p.Kind {
	case "flask", "fastapi", "django", "node", "laravel", "go":
		return true
	}
	return fileExists(filepath.Join(p.RootPath, "requirements.txt")) ||
		fileExists(filepath.Join(p.RootPath, "package.json"))
}

func depsPlanFor(p Project) (depsPlan, error) {
	if !dirExists(p.RootPath) {
		return depsPlan{}, fmt.Errorf("Folder proyek tidak ditemukan: %s", p.RootPath)
	}
	reqPath := filepath.Join(p.RootPath, "requirements.txt")
	isPython := p.Kind == "flask" || p.Kind == "fastapi" || p.Kind == "django" ||
		fileExists(reqPath) ||
		(isCLIOrScript(p.Kind) && len(scanPythonFiles(p.RootPath)) > 0)
	if isPython && p.Kind != "node" && p.Kind != "laravel" && p.Kind != "go" {
		files := scanPythonFiles(p.RootPath)
		entryDir := "."
		if e, ok := bestPythonEntry(files, ""); ok {
			entryDir = e.Dir
			if !fileExists(reqPath) {
				if alt := filepath.Join(p.RootPath, entryDir, "requirements.txt"); fileExists(alt) {
					reqPath = alt
				}
			}
		}
		interp, found := findPythonInterpreter(p.RootPath, entryDir)
		if !found {
			return depsPlan{}, fmt.Errorf("Python tidak ditemukan — install Python dari python.org (centang Add to PATH) dulu, baru Install Dependensi.")
		}
		argv := append(append([]string{}, interp.Argv...), "-m", "pip", "install")
		if fileExists(reqPath) {
			argv = append(argv, "-r", reqPath)
		} else {
			switch p.Kind {
			case "fastapi":
				argv = append(argv, "fastapi", "uvicorn")
			case "django":
				argv = append(argv, "django")
			case "cli", "script":
				return depsPlan{}, fmt.Errorf("Tidak ada requirements.txt di folder proyek, jadi tidak ada dependensi yang bisa diinstall otomatis.")
			default:
				argv = append(argv, "flask")
			}
		}
		return depsPlan{Argv: argv, Display: joinArgvDisplay(argv), WorkDir: p.RootPath}, nil
	}
	switch p.Kind {
	case "node":
		if err := checkTool("npm"); err != nil {
			return depsPlan{}, err
		}
		return depsPlan{Shell: "npm install", Display: "npm install", WorkDir: p.RootPath}, nil
	case "laravel":
		if err := checkTool("composer"); err != nil {
			return depsPlan{}, err
		}
		return depsPlan{Shell: "composer install", Display: "composer install", WorkDir: p.RootPath}, nil
	case "go":
		if err := checkTool("go"); err != nil {
			return depsPlan{}, err
		}
		argv := []string{"go", "mod", "download"}
		return depsPlan{Argv: argv, Display: joinArgvDisplay(argv), WorkDir: p.RootPath}, nil
	}
	if fileExists(filepath.Join(p.RootPath, "package.json")) {
		if err := checkTool("npm"); err != nil {
			return depsPlan{}, err
		}
		return depsPlan{Shell: "npm install", Display: "npm install", WorkDir: p.RootPath}, nil
	}
	return depsPlan{}, fmt.Errorf("Tidak ada dependensi yang bisa diinstall otomatis untuk jenis proyek ini.")
}

var _ = runtime.GOOS
