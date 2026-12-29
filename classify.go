package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Klasifikasi server web vs program terminal (CLI) vs script sekali
// jalan. Akar kasus Suara Ku v3.0.2: suara_tts.py menunggu
// input("Masukkan teks: ") — bukan server yang listening di port,
// jadi tidak bisa diberi URL LAN/publik/tunnel.

const cliWarningTail = " Program ini menunggu ketikan di terminal, bukan website, jadi tidak bisa diberi URL LAN/publik/tunnel. " +
	"Untuk dihosting, buat versi web-nya (mis. halaman form yang memproses teks di server), lalu tambahkan folder versi web itu sebagai proyek baru."

func cliWarning(entry, evidence string) string {
	s := "Ini program terminal (CLI)"
	if entry != "" {
		s += ": " + entry
	}
	if evidence != "" {
		s += " terdeteksi memakai " + evidence
	}
	return s + " dan tidak ada pola server web (tidak membuka port)." + cliWarningTail
}

func scriptNote(entry string) string {
	s := "Ini script sekali jalan"
	if entry != "" {
		s += ": " + entry
	}
	return s + " — dijalankan sampai selesai, output-nya masuk log. Bukan server, jadi tidak ada URL LAN/publik/tunnel."
}

func isCLIOrScript(kind string) bool { return kind == "cli" || kind == "script" }

// ---------- pola Python ----------

var (
	pyInputRe   = regexp.MustCompile(`(?m)(?:^|[^\w.])(?:input|raw_input)\s*\(`)
	pyRouteRe   = regexp.MustCompile(`(?m)@\w+\.(?:route|get|post|put|patch|delete)\s*\(`)
	pyAppRunRe  = regexp.MustCompile(`(?m)\b\w+\.run\s*\(`)
	pyPortEnvRe = regexp.MustCompile(`(?:environ(?:\.get)?\s*[\[(]\s*["']PORT["']|getenv\s*\(\s*["']PORT["'])`)
)

// classifyPythonContent mengisi pola interaktif/web satu file .py.
func classifyPythonContent(pe *pyEntry, content string) {
	switch {
	case pyInputRe.MatchString(content):
		pe.Interactive, pe.InteractiveEvidence = true, "input(...)"
	case strings.Contains(content, "click.prompt") || strings.Contains(content, "typer.prompt"):
		pe.Interactive, pe.InteractiveEvidence = true, "click.prompt(...)"
	case strings.Contains(content, "getpass"):
		pe.Interactive, pe.InteractiveEvidence = true, "getpass(...)"
	case strings.Contains(content, "sys.stdin.read") || strings.Contains(content, "sys.stdin.readline"):
		pe.Interactive, pe.InteractiveEvidence = true, "sys.stdin"
	}
	// Pola server web yang kuat.
	switch {
	case strings.Contains(content, "Flask("):
		pe.Web, pe.WebEvidence = true, "Flask(...)"
	case strings.Contains(content, "FastAPI("):
		pe.Web, pe.WebEvidence = true, "FastAPI(...)"
	case pe.File == "manage.py" && strings.Contains(content, "django"):
		pe.Web, pe.WebEvidence = true, "manage.py Django"
	case strings.Contains(content, "uvicorn.run"):
		pe.Web, pe.WebEvidence = true, "uvicorn.run(...)"
	case strings.Contains(content, "web.run_app"):
		pe.Web, pe.WebEvidence = true, "web.run_app(...)"
	case strings.Contains(content, "ThreadingHTTPServer") || strings.Contains(content, "HTTPServer(") ||
		strings.Contains(content, "http.server"):
		pe.Web, pe.WebEvidence = true, "http.server"
	case strings.Contains(content, "socketserver"):
		pe.Web, pe.WebEvidence = true, "socketserver"
	case pyRouteRe.MatchString(content):
		pe.Web, pe.WebEvidence = true, "route decorator (@app.route)"
	case pyAppRunRe.MatchString(content) && (strings.Contains(content, "flask") || strings.Contains(content, "bottle") ||
		strings.Contains(content, "host=") || strings.Contains(content, "port=")):
		pe.Web, pe.WebEvidence = true, "app.run(...)"
	case strings.Contains(content, ".listen(") && strings.Contains(content, "socket"):
		pe.Web, pe.WebEvidence = true, "socket listen"
	case pyPortEnvRe.MatchString(content) && (strings.Contains(content, "flask") || strings.Contains(content, "fastapi") ||
		strings.Contains(content, "uvicorn") || strings.Contains(content, "http")):
		pe.Web, pe.WebEvidence = true, "membaca env PORT"
	}
	if strings.Contains(content, `__name__`) && strings.Contains(content, "__main__") {
		pe.HasMain = true
	}
}

// bestInteractivePythonEntry: entry CLI terbaik (bukan file contoh).
func bestInteractivePythonEntry(files []pyEntry) (pyEntry, bool) {
	for _, f := range files { // sudah terurut skor menurun
		if f.Interactive && !f.Web && f.Score > -20 {
			return f, true
		}
	}
	return pyEntry{}, false
}

// bestScriptPythonEntry: entry sekali jalan yang masuk akal dipilih.
func bestScriptPythonEntry(files []pyEntry, hasReq bool) (pyEntry, bool) {
	for _, f := range files {
		if f.Web || f.Interactive || f.Score <= 0 {
			continue
		}
		if hasReq || f.HasMain || f.Score >= 40 {
			return f, true
		}
	}
	return pyEntry{}, false
}

// ---------- pemindaian generik Node/PHP/Go ----------

type sourceClass struct {
	Web         bool
	WebEvidence string
	Interactive bool
	IntEvidence string
	Entry       string // file entry relatif (pemisah "/")
	Files       []string
}

// scanSourceFiles membaca file berekstensi tertentu di root +
// subfolder satu tingkat (melewati vendor/node_modules/venv dll).
func scanSourceFiles(root string, exts ...string) []struct{ Rel, Content string } {
	var out []struct{ Rel, Content string }
	scan := func(dirAbs, dirRel string) {
		entries, err := os.ReadDir(dirAbs)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			lower := strings.ToLower(e.Name())
			match := false
			for _, ext := range exts {
				if strings.HasSuffix(lower, ext) {
					match = true
				}
			}
			if !match {
				continue
			}
			rel := e.Name()
			if dirRel != "." {
				rel = dirRel + "/" + e.Name()
			}
			out = append(out, struct{ Rel, Content string }{rel, readFileStr(filepath.Join(dirAbs, e.Name()))})
		}
	}
	scan(root, ".")
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if !e.IsDir() || skipPyDirs[e.Name()] || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		scan(filepath.Join(root, e.Name()), e.Name())
	}
	sort.SliceStable(out, func(i, j int) bool {
		// File root didahulukan.
		ri, rj := strings.Contains(out[i].Rel, "/"), strings.Contains(out[j].Rel, "/")
		if ri != rj {
			return rj
		}
		return out[i].Rel < out[j].Rel
	})
	return out
}

func classifyNodeSources(root string) sourceClass {
	var sc sourceClass
	for _, f := range scanSourceFiles(root, ".js", ".mjs", ".cjs", ".ts") {
		if strings.HasSuffix(f.Rel, ".d.ts") {
			continue
		}
		sc.Files = append(sc.Files, f.Rel)
		c := f.Content
		if !sc.Interactive {
			switch {
			case strings.Contains(c, "readline"):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "readline", f.Rel
			case strings.Contains(c, "process.stdin"):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "process.stdin", f.Rel
			case strings.Contains(c, "prompt-sync") || strings.Contains(c, "inquirer"):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "prompt interaktif", f.Rel
			}
		}
		if !sc.Web {
			switch {
			case strings.Contains(c, "createServer("):
				sc.Web, sc.WebEvidence = true, "http.createServer(...)"
			case strings.Contains(c, ".listen("):
				sc.Web, sc.WebEvidence = true, "server.listen(...)"
			case strings.Contains(c, "express(") || strings.Contains(c, "fastify(") ||
				strings.Contains(c, "new Koa(") || strings.Contains(c, "Hapi.server"):
				sc.Web, sc.WebEvidence = true, "framework web Node"
			case strings.Contains(c, "process.env.PORT"):
				sc.Web, sc.WebEvidence = true, "membaca env PORT"
			}
		}
	}
	if sc.Entry == "" && len(sc.Files) > 0 {
		sc.Entry = preferredEntry(sc.Files, "index.js", "server.js", "app.js", "main.js", "index.mjs", "main.mjs")
	}
	return sc
}

func classifyPHPSources(root string) sourceClass {
	var sc sourceClass
	for _, f := range scanSourceFiles(root, ".php") {
		sc.Files = append(sc.Files, f.Rel)
		c := f.Content
		if !sc.Interactive {
			switch {
			case strings.Contains(c, "fgets(STDIN") || strings.Contains(c, "fread(STDIN"):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "fgets(STDIN)", f.Rel
			case strings.Contains(c, "readline("):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "readline(...)", f.Rel
			case strings.Contains(c, "STDIN"):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "STDIN", f.Rel
			}
		}
		if !sc.Web {
			switch {
			case strings.Contains(c, "$_GET") || strings.Contains(c, "$_POST") ||
				strings.Contains(c, "$_REQUEST") || strings.Contains(c, "$_FILES"):
				sc.Web, sc.WebEvidence = true, "menangani request web ($_GET/$_POST)"
			case strings.Contains(c, "header(") && strings.Contains(c, "Content-Type"):
				sc.Web, sc.WebEvidence = true, "mengirim header HTTP"
			}
		}
	}
	if sc.Entry == "" && len(sc.Files) > 0 {
		sc.Entry = preferredEntry(sc.Files, "index.php", "main.php", "script.php")
	}
	return sc
}

var goScanRe = regexp.MustCompile(`\bfmt\.Scan(?:ln|f)?\s*\(`)

func classifyGoSources(root string) sourceClass {
	var sc sourceClass
	for _, f := range scanSourceFiles(root, ".go") {
		if strings.HasSuffix(f.Rel, "_test.go") {
			continue
		}
		sc.Files = append(sc.Files, f.Rel)
		c := f.Content
		if !sc.Interactive {
			switch {
			case goScanRe.MatchString(c):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "fmt.Scan(...)", f.Rel
			case strings.Contains(c, "bufio.NewScanner(os.Stdin)") || strings.Contains(c, "bufio.NewReader(os.Stdin)"):
				sc.Interactive, sc.IntEvidence, sc.Entry = true, "membaca os.Stdin", f.Rel
			}
		}
		if !sc.Web {
			switch {
			case strings.Contains(c, "ListenAndServe"):
				sc.Web, sc.WebEvidence = true, "http.ListenAndServe(...)"
			case strings.Contains(c, "http.Handle") || strings.Contains(c, "http.NewServeMux"):
				sc.Web, sc.WebEvidence = true, "handler HTTP Go"
			case strings.Contains(c, ".Listen("):
				sc.Web, sc.WebEvidence = true, "server Listen(...)"
			case regexp.MustCompile(`\.Run\(\s*":\d+"`).MatchString(c):
				sc.Web, sc.WebEvidence = true, "Run(\":port\")"
			case strings.Contains(c, `Getenv("PORT")`) || strings.Contains(c, `LookupEnv("PORT")`):
				sc.Web, sc.WebEvidence = true, "membaca env PORT"
			}
		}
	}
	if sc.Entry == "" {
		sc.Entry = "main.go"
	}
	return sc
}

func preferredEntry(files []string, names ...string) string {
	for _, n := range names {
		for _, f := range files {
			if f == n {
				return f
			}
		}
	}
	if len(files) > 0 {
		return files[0]
	}
	return ""
}

// healProjectKind mendeteksi ulang proyek tersimpan yang jenisnya
// ternyata CLI/script (mis. Suara Ku tersimpan "flask" padahal entry
// CLI). Perintah manual bebas pengguna dihormati: hanya menyembuhkan
// bila perintah kosong / perintah default lama / perintah menunjuk
// entry CLI itu sendiri. Mengembalikan proyek (mungkin jenis baru)
// + deteksi + berubah?
func healProjectKind(p Project) (Project, Detection, bool) {
	if p.RootPath == "" || !dirExists(p.RootPath) || p.Kind == "proxy" || p.Kind == "static" {
		return p, Detection{}, false
	}
	det := detectProject(p.RootPath)
	// Hanya sembuhkan bila entry CLI/script sungguhan ketemu;
	// deteksi ambigu (requirements tanpa entry) tidak mengubah jenis.
	if !isCLIOrScript(det.Kind) || det.Kind == p.Kind || det.Entry == "" {
		return p, det, false
	}
	cmd := strings.TrimSpace(p.Command)
	manual := cmd != "" && !oldDefaultPyRe.MatchString(cmd) && !oldDefaultUviRe.MatchString(cmd)
	if manual {
		// Perintah manual yang menunjuk entry CLI yang sama tetap
		// disembuhkan; perintah bebas lain dihormati apa adanya.
		entryBase := filepath.Base(det.Entry)
		if entryBase == "" || !strings.Contains(cmd, entryBase) {
			return p, det, false
		}
	}
	old := p.Kind
	p.Kind = det.Kind
	_ = old
	return p, det, true
}
