package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Detection struct {
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	Command     string   `json:"command"`
	Port        int      `json:"port"` // 0 = otomatis
	Alias       string   `json:"alias"`
	Name        string   `json:"name"`
	Note        string   `json:"note"`
	SPA         bool     `json:"spa"`
	Evidence    []string `json:"evidence"`
	Entry       string   `json:"entry,omitempty"`       // file utama terdeteksi
	WorkDir     string   `json:"workDir,omitempty"`     // subfolder entry (relatif)
	Python      string   `json:"python,omitempty"`      // interpreter terpilih
	PyFiles     []string `json:"pyFiles,omitempty"`     // semua file .py yang ditemukan
	Interactive bool     `json:"interactive,omitempty"` // program terminal menunggu ketikan
	OneShot     bool     `json:"oneShot,omitempty"`     // script sekali jalan / CLI
	Warning     string   `json:"warning,omitempty"`     // peringatan CLI/script untuk UI
}

func kindLabel(kind string) string {
	switch kind {
	case "static":
		return "Website Statis"
	case "php":
		return "PHP Native"
	case "laravel":
		return "Laravel"
	case "node":
		return "Node.js"
	case "go":
		return "Go"
	case "django":
		return "Django"
	case "flask":
		return "Flask"
	case "fastapi":
		return "FastAPI"
	case "proxy":
		return "Proxy (sudah jalan)"
	case "cli":
		return "Program Terminal (CLI)"
	case "script":
		return "Script Sekali Jalan"
	default:
		return "Custom"
	}
}

func readFileStr(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if len(b) > 256*1024 {
		b = b[:256*1024]
	}
	return string(b)
}

// detectPython mengisi Detection dari pemindaian entry Python.
// Mengembalikan true bila proyek Python dikenali.
func detectPython(root string, d *Detection) bool {
	files := scanPythonFiles(root)
	if len(files) > 0 {
		for _, f := range files {
			d.PyFiles = append(d.PyFiles, f.Rel)
			if len(d.PyFiles) >= 12 {
				break
			}
		}
	}
	hasReq := fileExists(filepath.Join(root, "requirements.txt"))
	entry, ok := bestPythonEntry(files, "flask")
	framework := "flask"
	if !ok {
		entry, ok = bestPythonEntry(files, "fastapi")
		framework = "fastapi"
	}
	if !ok {
		entry, ok = bestPythonEntry(files, "django")
		framework = "django"
	}
	if !ok {
		// Server Python generik (bottle run/http.server/socket listen).
		for _, f := range files {
			if f.Web && f.Framework == "generic" && f.Score > 0 {
				entry, framework, ok = f, "generic", true
				break
			}
		}
	}
	// Bukan server web: program terminal interaktif? Walau
	// requirements.txt berisi flask, input(...) tanpa Flask(...)
	// adalah CLI (kasus Suara Ku), bukan Flask.
	otherWebMarkers := fileExists(filepath.Join(root, "index.html")) ||
		fileExists(filepath.Join(root, "package.json")) ||
		fileExists(filepath.Join(root, "index.php"))
	if !ok {
		if e, found := bestInteractivePythonEntry(files); found && (hasReq || !otherWebMarkers) {
			entry, framework, ok = e, "cli", true
		}
	}
	if !ok {
		if e, found := bestScriptPythonEntry(files, hasReq); found && (hasReq || !otherWebMarkers) {
			entry, framework, ok = e, "script", true
		}
	}
	if !ok {
		if hasReq {
			d.Kind, d.Label = "script", "Script Sekali Jalan"
			d.OneShot = true
			d.Evidence = []string{"requirements.txt"}
			if len(files) > 0 {
				d.Note = "Ada requirements.txt, tetapi tidak ada file .py yang berisi pola server web Flask(...)/FastAPI(...), program terminal, atau script utama yang jelas. File .py yang ada: " +
					pyFileNames(files, 8) + ". Bila salah satunya aplikasi Anda, isi perintah start manual di langkah berikutnya."
			} else {
				d.Note = "Ada requirements.txt tetapi tidak ada file .py di folder ini. Periksa folder proyeknya — mungkin file aplikasi ada di subfolder lain."
			}
			d.Warning = d.Note
			return true
		}
		return false
	}

	interp, interpFound := findPythonInterpreter(root, entry.Dir)
	pyCmd := pythonDisplayCmd(root, entry.Dir)
	d.Entry = entry.Rel
	if entry.Dir != "." {
		d.WorkDir = entry.Dir
	}
	if interpFound {
		d.Python = interp.Display
	}
	d.Evidence = []string{entry.Rel}
	if entry.WebEvidence != "" {
		d.Evidence = append(d.Evidence, entry.WebEvidence)
	}
	if entry.InteractiveEvidence != "" {
		d.Evidence = append(d.Evidence, entry.InteractiveEvidence)
	}
	if hasReq {
		d.Evidence = append(d.Evidence, "requirements.txt")
	}
	venvNote := ""
	if interpFound && interp.Venv {
		venvNote = " Memakai Python dari venv proyek."
	}
	subNote := ""
	if entry.Dir != "." {
		subNote = " File utama ada di subfolder " + entry.Dir + "/."
	}
	switch framework {
	case "flask":
		d.Kind, d.Label = "flask", "Flask"
		if interpFound {
			argv, note := flaskArgv(interp, entry, "{port}")
			d.Command = joinArgvDisplay(argv)
			if note != "" {
				d.Note = note + venvNote + subNote
			} else {
				d.Note = "Flask terdeteksi di " + entry.Rel + ", dijalankan lewat flask CLI agar port pasti benar." + venvNote + subNote
			}
		} else {
			d.Command = pyCmd + " -m flask --app " + entry.Module + " run --host 127.0.0.1 --port {port}"
			d.Note = "Flask terdeteksi di " + entry.Rel + ", tetapi Python belum ketemu di PATH. Install Python dari python.org (centang Add to PATH)." + subNote
		}
	case "fastapi":
		d.Kind, d.Label = "fastapi", "FastAPI"
		if interpFound {
			d.Command = joinArgvDisplay(fastapiArgv(interp, entry, "{port}"))
		} else {
			appVar := entry.AppVar
			if appVar == "" {
				appVar = "app"
			}
			d.Command = pyCmd + " -m uvicorn " + entry.Module + ":" + appVar + " --host 127.0.0.1 --port {port}"
		}
		d.Note = "FastAPI terdeteksi di " + entry.Rel + ", dijalankan lewat uvicorn." + venvNote + subNote
	case "django":
		d.Kind, d.Label = "django", "Django"
		d.Command = pyCmd + " manage.py runserver 127.0.0.1:{port}"
		d.Note = "Django terdeteksi (" + entry.Rel + "). Jalankan migrate dulu bila database belum siap." + venvNote + subNote
	case "cli":
		d.Kind, d.Label = "cli", "Program Terminal (CLI)"
		d.Interactive, d.OneShot = true, true
		d.Command = pyCmd + " " + quoteShellArg(entry.File)
		d.Warning = cliWarning(entry.Rel, entry.InteractiveEvidence)
		d.Note = d.Warning + venvNote + subNote +
			" Anda tetap boleh menyimpannya; tombol Jalankan Sekali hanya untuk melihat output-nya di log (stdin tertutup)."
	case "script":
		d.Kind, d.Label = "script", "Script Sekali Jalan"
		d.OneShot = true
		d.Command = pyCmd + " " + quoteShellArg(entry.File)
		d.Warning = scriptNote(entry.Rel)
		d.Note = d.Warning + venvNote + subNote
	default: // generic server Python (pola web tanpa framework dikenal)
		d.Kind, d.Label = "flask", "Python"
		d.Command = pyCmd + " " + quoteShellArg(entry.File)
		d.Note = "Server Python terdeteksi (" + entry.WebEvidence + "), file utama " + entry.Rel + " dijalankan langsung. Pastikan membaca env PORT." + venvNote + subNote
	}
	if entry.Web && entry.Interactive {
		d.Note += " Ada pola " + entry.InteractiveEvidence + " juga di file ini, tetapi pola server web " +
			entry.WebEvidence + " yang menang — proyek tetap dihosting sebagai website."
	}
	return true
}

// detectProject mengenali jenis proyek dari isi folder.
func detectProject(root string) Detection {
	root = strings.TrimSpace(root)
	name := filepath.Base(root)
	d := Detection{Kind: "custom", Label: "Custom", Name: name, Alias: slugify(name)}
	if root == "" || !dirExists(root) {
		d.Note = "Folder belum ditemukan. Periksa kembali path-nya."
		return d
	}
	has := func(f string) bool { return fileExists(filepath.Join(root, f)) }

	// Laravel
	if has("artisan") {
		d.Kind, d.Label = "laravel", "Laravel"
		d.Command = "php artisan serve --host=127.0.0.1 --port {port}"
		d.Evidence = []string{"artisan"}
		if has("composer.json") {
			d.Evidence = append(d.Evidence, "composer.json")
		}
		if !fileExists(filepath.Join(root, "vendor", "autoload.php")) {
			d.Note = "Folder vendor/ belum ada — klik Install Dependensi (composer install) setelah proyek tersimpan."
		} else {
			d.Note = "Laravel siap. Port diatur otomatis lewat artisan serve."
		}
		return d
	}
	// Go
	if has("go.mod") {
		d.Kind, d.Label = "go", "Go"
		d.Command = "go run ."
		d.Evidence = []string{"go.mod"}
		port, usesEnv := scanGoPort(root)
		flags := scanGoStartFlags(root)
		if flags.port {
			d.Command += " --port={port}"
			if flags.host {
				d.Command += " --host=127.0.0.1"
			}
			if flags.noBrowser {
				d.Command += " --no-browser"
			}
		}
		sc := classifyGoSources(root)
		d.Entry = sc.Entry
		if sc.WebEvidence != "" {
			d.Evidence = append(d.Evidence, sc.WebEvidence)
		}
		if sc.IntEvidence != "" {
			d.Evidence = append(d.Evidence, sc.IntEvidence)
		}
		switch {
		case sc.Interactive && !sc.Web:
			d.Kind, d.Label = "cli", "Program Terminal (CLI)"
			d.Interactive, d.OneShot = true, true
			d.Warning = cliWarning(sc.Entry, sc.IntEvidence)
			d.Note = d.Warning + " Anda tetap boleh menyimpannya; tombol Jalankan Sekali hanya untuk melihat output-nya di log (stdin tertutup)."
		case !sc.Web && !usesEnv && port == 0 && len(sc.Files) > 0:
			d.Kind, d.Label = "script", "Script Sekali Jalan"
			d.OneShot = true
			d.Warning = scriptNote(sc.Entry)
			d.Note = d.Warning
		case usesEnv:
			d.Note = "Kode membaca PORT dari environment — port dialokasikan otomatis."
			if flags.port {
				d.Note = "Port dialokasikan otomatis melalui flag --port yang terdeteksi."
			}
		case port > 0:
			d.Port = port
			d.Note = fmt.Sprintf("Port hardcoded :%d terdeteksi di kode Go, port itu yang dipakai.", port)
		case flags.port:
			d.Note = "Flag --port terdeteksi. Port internal dialokasikan otomatis saat proyek dijalankan."
		default:
			d.Note = "Server Go terdeteksi (" + sc.WebEvidence + "). Pastikan aplikasi membaca PORT dari environment atau samakan port di kode."
		}
		if sc.Web && sc.Interactive {
			d.Note += " Ada pola " + sc.IntEvidence + " juga, tetapi pola server web " + sc.WebEvidence + " yang menang."
		}
		return d
	}
	// Python Flask/FastAPI/Django — dipindai semua file .py, bukan
	// hanya app.py/main.py. Didahulukan dari Node/PHP agar proyek
	// Python yang punya package.json/index.html pendukung tetap benar.
	if detectPython(root, &d) {
		return d
	}
	// Node (package.json, atau entry JS tanpa website statis)
	if has("package.json") || (!has("index.html") &&
		(has("index.js") || has("main.js") || has("server.js") || has("app.js"))) {
		d.Kind, d.Label = "node", "Node.js"
		d.Evidence = []string{"package.json"}
		var pkg struct {
			Scripts      map[string]string `json:"scripts"`
			Dependencies map[string]string `json:"dependencies"`
			DevDeps      map[string]string `json:"devDependencies"`
		}
		_ = json.Unmarshal([]byte(readFileStr(filepath.Join(root, "package.json"))), &pkg)
		deps := map[string]bool{}
		for k := range pkg.Dependencies {
			deps[k] = true
		}
		for k := range pkg.DevDeps {
			deps[k] = true
		}
		switch {
		case deps["next"]:
			d.Label = "Next.js"
			d.Command = "npm run dev -- --port {port} --hostname 127.0.0.1"
			d.Note = "Next.js terdeteksi. Klik Install Dependensi (npm install) bila node_modules belum ada."
		case deps["vite"]:
			d.Label = "Node.js / Vite"
			d.Command = "npm run dev -- --port {port} --host 127.0.0.1"
			d.Note = "Vite terdeteksi. Untuk URL publik, tambahkan host ke server.allowedHosts di vite.config bila muncul error blocked host."
		case pkg.Scripts["start"] != "":
			d.Command = "npm run start"
			d.Note = "Script start terdeteksi. Pastikan aplikasi membaca PORT dari environment."
		case pkg.Scripts["dev"] != "":
			d.Command = "npm run dev"
			d.Note = "Script dev terdeteksi. Pastikan aplikasi membaca PORT dari environment."
		default:
			d.Command = "node index.js"
			d.Note = "package.json tanpa script start/dev — perintah diisi node index.js, sesuaikan bila perlu."
		}
		// Klasifikasi CLI/script: readline/process.stdin tanpa pola
		// server web bukan website, walau ada package.json.
		sc := classifyNodeSources(root)
		webDeps := deps["next"] || deps["vite"] || deps["express"] || deps["fastify"] ||
			deps["koa"] || deps["@hapi/hapi"] || deps["nuxt"] || deps["astro"] || deps["@nestjs/core"]
		scriptText := pkg.Scripts["start"] + " " + pkg.Scripts["dev"]
		webScript := strings.Contains(scriptText, "vite") || strings.Contains(scriptText, "next") ||
			strings.Contains(scriptText, "nuxt") || strings.Contains(scriptText, "astro") ||
			strings.Contains(scriptText, "remix") || strings.Contains(scriptText, "webpack serve")
		d.Entry = sc.Entry
		if sc.WebEvidence != "" {
			d.Evidence = append(d.Evidence, sc.WebEvidence)
		}
		if sc.IntEvidence != "" {
			d.Evidence = append(d.Evidence, sc.IntEvidence)
		}
		switch {
		case sc.Interactive && !sc.Web && !webDeps && !webScript:
			d.Kind, d.Label = "cli", "Program Terminal (CLI)"
			d.Interactive, d.OneShot = true, true
			d.Command = "node " + quoteShellArg(sc.Entry)
			d.Warning = cliWarning(sc.Entry, sc.IntEvidence)
			d.Note = d.Warning + " Anda tetap boleh menyimpannya; tombol Jalankan Sekali hanya untuk melihat output-nya di log (stdin tertutup)."
		case !sc.Web && !webDeps && !webScript && sc.Entry != "" && fileExists(filepath.Join(root, filepath.FromSlash(sc.Entry))):
			d.Kind, d.Label = "script", "Script Sekali Jalan"
			d.OneShot = true
			d.Command = "node " + quoteShellArg(sc.Entry)
			d.Warning = scriptNote(sc.Entry)
			d.Note = d.Warning
		default:
			if sc.Web && sc.Interactive {
				d.Note += " Ada pola " + sc.IntEvidence + " juga, tetapi pola server web " + sc.WebEvidence + " yang menang."
			}
		}
		if !dirExists(filepath.Join(root, "node_modules")) && !isCLIOrScript(d.Kind) {
			d.Note += " Folder node_modules belum ada — klik Install Dependensi (npm install)."
		}
		return d
	}
	// PHP: bedakan website (index.php/request web) vs program
	// terminal (fgets(STDIN)/readline) vs script sekali jalan.
	if sc := classifyPHPSources(root); (len(sc.Files) > 0 &&
		!(has("index.html") && !has("index.php") && !has("composer.json"))) || has("composer.json") {
		d.Entry = sc.Entry
		if sc.WebEvidence != "" {
			d.Evidence = append(d.Evidence, sc.WebEvidence)
		}
		if sc.IntEvidence != "" {
			d.Evidence = append(d.Evidence, sc.IntEvidence)
		}
		hasWebEntry := has("index.php") || fileExists(filepath.Join(root, "public", "index.php"))
		switch {
		case sc.Interactive && !sc.Web && !(hasWebEntry && sc.Entry != "index.php" && sc.Entry != "public/index.php"):
			// Entry interaktif adalah file utamanya (termasuk bila
			// namanya index.php tetapi isinya membaca STDIN).
			d.Kind, d.Label = "cli", "Program Terminal (CLI)"
			d.Interactive, d.OneShot = true, true
			d.Command = "php " + quoteShellArg(sc.Entry)
			d.Evidence = append([]string{sc.Entry}, d.Evidence...)
			d.Warning = cliWarning(sc.Entry, sc.IntEvidence)
			d.Note = d.Warning + " Anda tetap boleh menyimpannya; tombol Jalankan Sekali hanya untuk melihat output-nya di log (stdin tertutup)."
			return d
		case hasWebEntry || has("composer.json"):
			d.Kind, d.Label = "php", "PHP Native"
			d.Evidence = append([]string{"index.php"}, d.Evidence...)
			if fileExists(filepath.Join(root, "public", "index.php")) {
				d.Command = "php -S 127.0.0.1:{port} -t public"
				d.Note = "Folder public/ dipakai sebagai document root."
			} else {
				d.Command = "php -S 127.0.0.1:{port} -t ."
				d.Note = "Server bawaan PHP. Pastikan php ada di PATH."
			}
			if sc.Web && sc.Interactive {
				d.Note += " Ada pola " + sc.IntEvidence + " juga, tetapi pola web " + sc.WebEvidence + " yang menang."
			}
			return d
		default:
			d.Kind, d.Label = "script", "Script Sekali Jalan"
			d.OneShot = true
			d.Command = "php " + quoteShellArg(sc.Entry)
			d.Evidence = append([]string{sc.Entry}, d.Evidence...)
			d.Warning = scriptNote(sc.Entry)
			d.Note = d.Warning
			return d
		}
	}
	// Statis
	if has("index.html") {
		d.Kind, d.Label = "static", "Website Statis"
		d.SPA = true
		d.Evidence = []string{"index.html"}
		d.Note = "Tidak butuh runtime. SPA fallback aktif untuk rute tanpa file."
		return d
	}
	d.Note = "Jenis proyek tidak dikenali otomatis. Pilih jenis manual atau isi perintah start sendiri (pakai {port} untuk port otomatis)."
	return d
}

var goHardPortRe = regexp.MustCompile(`(?::|Run\(|ListenAndServe\([^)]*?:)(\d{4,5})["']`)

type goStartFlags struct {
	port      bool
	host      bool
	noBrowser bool
}

var (
	goPortFlagRe      = regexp.MustCompile(`flag\.(?:Int|IntVar)\s*\([^)]*["']port["']`)
	goHostFlagRe      = regexp.MustCompile(`flag\.(?:String|StringVar)\s*\([^)]*["']host["']`)
	goNoBrowserFlagRe = regexp.MustCompile(`flag\.(?:Bool|BoolVar)\s*\([^)]*["']no-browser["']`)
)

// scanGoStartFlags recognizes common stdlib flag names so the host can pass
// its allocated port to Go servers that use command-line flags instead of PORT.
func scanGoStartFlags(root string) goStartFlags {
	var flags goStartFlags
	for _, f := range scanSourceFiles(root, ".go") {
		if strings.HasSuffix(f.Rel, "_test.go") {
			continue
		}
		flags.port = flags.port || goPortFlagRe.MatchString(f.Content)
		flags.host = flags.host || goHostFlagRe.MatchString(f.Content)
		flags.noBrowser = flags.noBrowser || goNoBrowserFlagRe.MatchString(f.Content)
	}
	return flags
}

// scanGoPort mencari port hardcoded / pemakaian env PORT di file .go.
func scanGoPort(root string) (port int, usesEnv bool) {
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		content := readFileStr(filepath.Join(root, e.Name()))
		if strings.Contains(content, `Getenv("PORT")`) || strings.Contains(content, "LookupEnv(\"PORT\")") {
			usesEnv = true
		}
		if port == 0 {
			if m := goHardPortRe.FindStringSubmatch(content); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n >= 1024 && n <= 65535 {
					port = n
				}
			}
		}
	}
	if usesEnv {
		return 0, true
	}
	return port, false
}

// buildCommand menyusun string perintah start final (untuk tampilan/test).
// Command kosong = otomatis dari jenis. Preflight sungguhan ada di
// resolveStart; di sini tanpa cek impor modul.
func buildCommand(p Project, port int) string {
	plan, err := autoStartPlanForDisplay(p, port)
	if err == nil && plan.Display != "" {
		return plan.Display
	}
	cmd := strings.TrimSpace(p.Command)
	cmd = strings.ReplaceAll(cmd, "{port}", strconv.Itoa(port))
	cmd = strings.ReplaceAll(cmd, "{host}", "127.0.0.1")
	return cmd
}

func autoStartPlanForDisplay(p Project, port int) (startPlan, error) {
	if strings.TrimSpace(p.Command) != "" {
		shell := strings.ReplaceAll(p.Command, "{port}", strconv.Itoa(port))
		shell = strings.ReplaceAll(shell, "{host}", "127.0.0.1")
		return startPlan{Shell: shell, Display: shell, WorkDir: p.RootPath}, nil
	}
	return autoStartPlan(p, port, false)
}

// clearStaleViteHot menghapus public/hot Laravel bila Vite dev-nya mati.
func clearStaleViteHot(root string) bool {
	hot := filepath.Join(root, "public", "hot")
	content := strings.TrimSpace(readFileStr(hot))
	if content == "" {
		return false
	}
	re := regexp.MustCompile(`:(\d{2,5})`)
	m := re.FindStringSubmatch(content)
	if m == nil {
		return false
	}
	port, _ := strconv.Atoi(m[1])
	if port > 0 && !portListening(port) {
		return os.Remove(hot) == nil
	}
	return false
}
