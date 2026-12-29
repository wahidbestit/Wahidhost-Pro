package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// ---------- interpreter Python ----------

// pyInterpreter adalah interpreter terpilih: Argv siap exec langsung
// (tanpa shell, jadi path ber-spasi aman), Display untuk UI/log.
type pyInterpreter struct {
	Argv    []string
	Display string
	Venv    bool
	Stub    bool // stub Microsoft Store (WindowsApps) — pilihan terakhir
}

// findVenvPython mencari python di venv proyek (.venv/venv/env),
// di root maupun folder entry. Kedua layout (Windows Scripts\ dan
// Unix bin/) dicek agar mudah diuji; urutan sesuai OS.
func findVenvPython(root, entryDir string) string {
	dirs := []string{root}
	if entryDir != "" && entryDir != "." {
		dirs = append([]string{filepath.Join(root, entryDir)}, dirs...)
	}
	layouts := []string{
		filepath.Join("Scripts", "python.exe"),
		filepath.Join("bin", "python"),
		filepath.Join("bin", "python3"),
	}
	if runtime.GOOS != "windows" {
		layouts = []string{
			filepath.Join("bin", "python"),
			filepath.Join("bin", "python3"),
			filepath.Join("Scripts", "python.exe"),
		}
	}
	for _, dir := range dirs {
		for _, venv := range []string{".venv", "venv", "env"} {
			for _, layout := range layouts {
				p := filepath.Join(dir, venv, layout)
				if fileExists(p) {
					return p
				}
			}
		}
	}
	return ""
}

// isWindowsAppsStub mengenali alias python.exe Microsoft Store yang
// membuka Store bila Python asli belum terinstall.
func isWindowsAppsStub(path string) bool {
	p := strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	return strings.Contains(p, `\windowsapps\`)
}

// choosePythonInterpreter memilih interpreter (fungsi murni agar bisa
// diuji untuk Windows dari Linux). Prioritas: venv proyek, lalu di
// Windows `py -3`, python/python3 non-stub, stub Store terakhir.
func choosePythonInterpreter(goos string, lookPath func(string) (string, error), venv string) (pyInterpreter, bool) {
	if venv != "" {
		return pyInterpreter{Argv: []string{venv}, Display: venv, Venv: true}, true
	}
	if goos == "windows" {
		if p, err := lookPath("py"); err == nil && !isWindowsAppsStub(p) {
			return pyInterpreter{Argv: []string{p, "-3"}, Display: "py -3 (" + p + ")"}, true
		}
		var stub string
		for _, name := range []string{"python", "python3"} {
			p, err := lookPath(name)
			if err != nil {
				continue
			}
			if isWindowsAppsStub(p) {
				if stub == "" {
					stub = p
				}
				continue
			}
			return pyInterpreter{Argv: []string{p}, Display: name + " (" + p + ")"}, true
		}
		if stub != "" {
			return pyInterpreter{Argv: []string{stub}, Display: "python (alias Microsoft Store: " + stub + ")", Stub: true}, true
		}
		return pyInterpreter{}, false
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := lookPath(name); err == nil {
			return pyInterpreter{Argv: []string{p}, Display: name + " (" + p + ")"}, true
		}
	}
	return pyInterpreter{}, false
}

func findPythonInterpreter(root, entryDir string) (pyInterpreter, bool) {
	return choosePythonInterpreter(runtime.GOOS, exec.LookPath, findVenvPython(root, entryDir))
}

// pythonDisplayCmd nama perintah singkat untuk string perintah deteksi.
func pythonDisplayCmd(root, entryDir string) string {
	interp, ok := findPythonInterpreter(root, entryDir)
	if !ok {
		if runtime.GOOS == "windows" {
			return "py -3"
		}
		return "python3"
	}
	parts := make([]string, len(interp.Argv))
	for i, a := range interp.Argv {
		parts[i] = quoteShellArg(a)
	}
	return strings.Join(parts, " ")
}

// quoteShellArg mengutip argumen untuk cmd /C maupun sh -c.
func quoteShellArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"'$`\\&|;<>()^%!") {
		return s
	}
	// Di cmd, %VAR% di dalam kutip tetap diekspansi; path proyek jarang
	// mengandung %. Escape untuk sh: $ ` " \ di dalam kutip ganda.
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
	if runtime.GOOS == "windows" {
		// Backslash path Windows tidak boleh digandakan untuk cmd.
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return `"` + r.Replace(s) + `"`
}

func joinArgvDisplay(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = quoteShellArg(a)
	}
	return strings.Join(parts, " ")
}

// ---------- pemindaian entry Python ----------

type pyEntry struct {
	Rel                 string // relatif root, pemisah "/": mis. "suara.py", "src/app.py"
	Dir                 string // folder entry relatif root: "." atau "src"
	File                string // nama file: "suara.py"
	Module              string // nama modul: "suara"
	Framework           string // flask | fastapi | django | generic
	AppVar              string // variabel app: "app", "suara_app", "create_app", ""
	HasRun              bool   // ada .run( / uvicorn.run
	HasMain             bool   // ada if __name__ == "__main__"
	Web                 bool   // pola server web kuat (Flask(...)/route/listen/…)
	WebEvidence         string
	Interactive         bool // menunggu ketikan terminal (input(...) dll)
	InteractiveEvidence string
	Score               int
}

var (
	flaskCtorRe   = regexp.MustCompile(`(?m)^[ \t]*(\w+)\s*=\s*Flask\s*\(`)
	fastapiCtorRe = regexp.MustCompile(`(?m)^[ \t]*(\w+)\s*=\s*FastAPI\s*\(`)
	createAppRe   = regexp.MustCompile(`(?m)^def\s+(create_app)\s*\(`)
	skipPyDirs    = map[string]bool{
		".venv": true, "venv": true, "env": true, "node_modules": true,
		".git": true, "__pycache__": true, "dist": true, "build": true,
		".next": true, "vendor": true, ".idea": true, ".vscode": true,
		"site-packages": true, ".tox": true, ".mypy_cache": true,
	}
)

// scanPythonFiles memindai file .py di root + subfolder satu tingkat.
func scanPythonFiles(root string) []pyEntry {
	var out []pyEntry
	scanDir := func(dirAbs, dirRel string) {
		entries, err := os.ReadDir(dirAbs)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".py") {
				continue
			}
			content := readFileStr(filepath.Join(dirAbs, e.Name()))
			rel := e.Name()
			if dirRel != "." {
				rel = dirRel + "/" + e.Name()
			}
			pe := pyEntry{
				Rel: rel, Dir: dirRel, File: e.Name(),
				Module: strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())),
			}
			switch {
			case e.Name() == "manage.py" && strings.Contains(content, "django"):
				pe.Framework = "django"
				pe.Score = 120
			case strings.Contains(content, "FastAPI("):
				pe.Framework = "fastapi"
				pe.Score = 100
				if m := fastapiCtorRe.FindStringSubmatch(content); m != nil {
					pe.AppVar = m[1]
				}
			case strings.Contains(content, "Flask("):
				pe.Framework = "flask"
				pe.Score = 100
				if m := flaskCtorRe.FindStringSubmatch(content); m != nil {
					pe.AppVar = m[1]
				} else if m := createAppRe.FindStringSubmatch(content); m != nil {
					pe.AppVar = m[1]
				}
			case strings.Contains(content, "from flask import") || strings.Contains(content, "import flask"):
				pe.Framework = "flask"
				pe.Score = 60
			case strings.Contains(content, "from fastapi import") || strings.Contains(content, "import fastapi"):
				pe.Framework = "fastapi"
				pe.Score = 60
			default:
				pe.Framework = "generic"
			}
			if strings.Contains(content, ".run(") || strings.Contains(content, "uvicorn.run") {
				pe.HasRun = true
				pe.Score += 25
			}
			classifyPythonContent(&pe, content)
			if pe.Web {
				pe.Score += 30
			} else if pe.Interactive {
				// Entry CLI yang jelas: naikkan agar terpilih sebagai
				// entry utama (bukan file contoh), tapi tetap di bawah
				// server web sungguhan.
				pe.Score += 35
			}
			if pe.HasMain {
				pe.Score += 10
			}
			if dirRel == "." {
				pe.Score += 20
			}
			switch pe.Module {
			case "app", "main", "server", "wsgi", "manage":
				pe.Score += 10
			}
			// File contoh/test bukan entry utama (mis. contoh_llm.py
			// di samping suara_tts.py yang berisi Flask()).
			lower := strings.ToLower(pe.Module)
			for _, prefix := range []string{"contoh", "example", "sample", "demo", "test_", "uji"} {
				if strings.HasPrefix(lower, prefix) {
					pe.Score -= 40
					break
				}
			}
			out = append(out, pe)
			if len(out) >= 300 {
				return
			}
		}
	}
	scanDir(root, ".")
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if !e.IsDir() || skipPyDirs[e.Name()] || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		scanDir(filepath.Join(root, e.Name()), e.Name())
		if len(out) >= 300 {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// bestPythonEntry memilih entry framework terbaik; framework "" = apa saja.
// Untuk flask/fastapi/django entry harus berpola server web kuat —
// sekadar `import flask` + input(...) adalah program CLI, bukan Flask.
func bestPythonEntry(files []pyEntry, framework string) (pyEntry, bool) {
	for _, f := range files {
		if framework == "" || f.Framework == framework {
			if (framework == "flask" || framework == "fastapi" || framework == "django") && !f.Web {
				continue
			}
			if f.Score > 0 {
				return f, true
			}
		}
	}
	return pyEntry{}, false
}

func pyFileNames(files []pyEntry, max int) string {
	var names []string
	for _, f := range files {
		names = append(names, f.Rel)
		if len(names) >= max {
			break
		}
	}
	s := strings.Join(names, ", ")
	if len(files) > max {
		s += ", …"
	}
	return s
}

// flaskArgv menyusun perintah Flask lewat flask CLI agar port pasti
// benar. Mengembalikan argv + catatan bila fallback ke `python file.py`.
func flaskArgv(interp pyInterpreter, entry pyEntry, port string) ([]string, string) {
	// Nama modul ber-spasi/karakter aneh tidak bisa diimpor flask CLI.
	if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(entry.Module) {
		return append(append([]string{}, interp.Argv...), entry.File),
			"Nama file " + entry.File + " tidak bisa jadi modul Flask CLI — dijalankan langsung, pastikan membaca env PORT."
	}
	appRef := entry.Module
	switch {
	case entry.AppVar == "" && !entry.HasRun:
		// Variabel app tidak terdeteksi: flask CLI mencari
		// app/application/create_app sendiri.
	case entry.AppVar == "":
		return append(append([]string{}, interp.Argv...), entry.File),
			"Variabel aplikasi Flask tidak terdeteksi di " + entry.File + " — dijalankan langsung, pastikan membaca env PORT."
	case entry.AppVar != "app" && entry.AppVar != "application" && entry.AppVar != "create_app":
		appRef = entry.Module + ":" + entry.AppVar
	}
	argv := append(append([]string{}, interp.Argv...),
		"-m", "flask", "--app", appRef, "run", "--host", "127.0.0.1", "--port", port)
	return argv, ""
}

func fastapiArgv(interp pyInterpreter, entry pyEntry, port string) []string {
	appVar := entry.AppVar
	if appVar == "" {
		appVar = "app"
	}
	return append(append([]string{}, interp.Argv...),
		"-m", "uvicorn", entry.Module+":"+appVar, "--host", "127.0.0.1", "--port", port)
}
