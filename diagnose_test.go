package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeFlaskPackage membuat paket flask minimal agar test bisa
// menjalankan `python -m flask --app <modul> run --port N` sungguhan
// tanpa pip install / internet.
func fakeFlaskPackage(t *testing.T, root string) {
	t.Helper()
	write(t, filepath.Join(root, "flask", "__init__.py"), `
class Flask:
    def __init__(self, name):
        self.name = name
    def route(self, *a, **k):
        def deco(fn):
            return fn
        return deco
`)
	write(t, filepath.Join(root, "flask", "__main__.py"), `
import sys, importlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

args = sys.argv[1:]
app_ref = args[args.index("--app") + 1]
port = int(args[args.index("--port") + 1])
module_name = app_ref.split(":")[0]
importlib.import_module(module_name)

class H(BaseHTTPRequestHandler):
    def do_GET(self):
        body = ("halo dari " + app_ref).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass

print("flask palsu jalan di port", port, flush=True)
ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
`)
}

func makeVenv(t *testing.T, root string) string {
	t.Helper()
	py3, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 tidak ada")
	}
	venvPy := filepath.Join(root, ".venv", "bin", "python")
	if err := os.MkdirAll(filepath.Dir(venvPy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(py3, venvPy); err != nil {
		t.Skip("symlink venv gagal: " + err.Error())
	}
	return venvPy
}

// Skenario persis pengguna: D:\Koding Tugas\Suara Ku berisi .venv,
// requirements.txt, suara_tts.py (Flask), contoh_llm.py (contoh),
// TANPA app.py. Deteksi lama default ke `python app.py` -> exit 2.
func TestSuaraKuScenarioExact(t *testing.T) {
	t.Setenv("WAHIDHOST_SKIP_IMPORT_CHECK", "1")
	root := filepath.Join(t.TempDir(), "Koding Tugas", "Suara Ku")
	write(t, filepath.Join(root, "requirements.txt"), "flask\ngTTS\n")
	write(t, filepath.Join(root, "suara_tts.py"),
		"from flask import Flask, request\napp = Flask(__name__)\n\n@app.route('/tts')\ndef tts():\n    return 'suara'\n")
	write(t, filepath.Join(root, "contoh_llm.py"),
		"# contoh memanggil LLM\nprint('contoh saja')\n")
	write(t, filepath.Join(root, "README.md"), "# Suara Ku\n")
	write(t, filepath.Join(root, "contoh_1.mp3"), "dummy")
	venvPy := makeVenv(t, root)
	// Untuk uji perintah workaround manual pengguna di Windows.
	write(t, filepath.Join(root, ".venv", "Scripts", "python.exe"), "dummy")

	d := detectProject(root)
	if d.Kind != "flask" || d.Entry != "suara_tts.py" {
		t.Fatalf("deteksi kind=%q entry=%q note=%q", d.Kind, d.Entry, d.Note)
	}
	if !strings.Contains(d.Command, "suara_tts") || strings.Contains(d.Command, "app.py") ||
		strings.Contains(d.Command, "contoh_llm") {
		t.Fatalf("perintah deteksi salah: %q", d.Command)
	}
	if !strings.Contains(d.Command, ".venv") || !strings.Contains(d.Command, "--port {port}") {
		t.Fatalf("perintah harus memakai .venv + port dipaksakan: %q", d.Command)
	}
	if !strings.Contains(d.Python, ".venv") {
		t.Fatalf("interpreter harus dari .venv: %q", d.Python)
	}

	// Start dengan perintah kosong (config pengguna dari v3.0.1).
	plan, err := resolveStart(Project{Name: "Suara Ku", Kind: "flask", RootPath: root}, 8123)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Argv) == 0 || plan.Argv[0] != venvPy {
		t.Fatalf("argv harus exec langsung python .venv: %v", plan.Argv)
	}
	joined := strings.Join(plan.Argv, " ")
	if !strings.Contains(joined, "-m flask --app suara_tts run") || !strings.Contains(joined, "--port 8123") {
		t.Fatalf("argv flask salah: %q", joined)
	}

	// Perintah lama tersimpan `python app.py` disembuhkan otomatis.
	plan, err = resolveStart(Project{Name: "Suara Ku", Kind: "flask", RootPath: root, Command: "python app.py"}, 8124)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan.Argv, " "), "suara_tts") {
		t.Fatalf("penyembuhan perintah lama gagal: %v", plan.Argv)
	}
	if len(plan.Notes) == 0 || !strings.Contains(plan.Notes[0], "diganti otomatis") {
		t.Fatalf("catatan penyembuhan hilang: %v", plan.Notes)
	}

	// Workaround manual pengguna tetap diterima preflight.
	plan, err = resolveStart(Project{Name: "Suara Ku", Kind: "flask", RootPath: root,
		Command: `.venv\Scripts\python.exe -m flask --app suara_tts run --host=127.0.0.1 --port {port}`}, 8125)
	if err != nil {
		t.Fatalf("workaround manual ditolak: %v", err)
	}
	if !strings.Contains(plan.Display, "--port 8125") {
		t.Fatalf("port workaround tidak diganti: %q", plan.Display)
	}
}

func TestFlaskSubfolderNonstandardVarAndFastAPIName(t *testing.T) {
	t.Setenv("WAHIDHOST_SKIP_IMPORT_CHECK", "1")
	root := t.TempDir()
	write(t, filepath.Join(root, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root, "backend", "server_app.py"),
		"from flask import Flask\nsuara_app = Flask(__name__)\n")
	d := detectProject(root)
	if d.Entry != "backend/server_app.py" || d.WorkDir != "backend" {
		t.Fatalf("entry subfolder=%q workdir=%q", d.Entry, d.WorkDir)
	}
	if !strings.Contains(d.Command, "--app server_app:suara_app") {
		t.Fatalf("variabel nonstandar tidak dipakai: %q", d.Command)
	}
	plan, err := resolveStart(Project{Kind: "flask", RootPath: root}, 8200)
	if err != nil {
		t.Fatal(err)
	}
	if plan.WorkDir != filepath.Join(root, "backend") {
		t.Fatalf("workdir plan=%q", plan.WorkDir)
	}

	root2 := t.TempDir()
	write(t, filepath.Join(root2, "api_suara.py"),
		"from fastapi import FastAPI\naplikasi = FastAPI()\n")
	d2 := detectProject(root2)
	if d2.Kind != "fastapi" || !strings.Contains(d2.Command, "uvicorn api_suara:aplikasi") {
		t.Fatalf("fastapi deteksi kind=%q cmd=%q", d2.Kind, d2.Command)
	}
}

func TestPreflightMissingEntryDiagnosis(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root, "contoh_llm.py"), "print('contoh')\n")
	_, err := resolveStart(Project{Name: "X", Kind: "flask", RootPath: root}, 8300)
	if err == nil {
		t.Fatal("harus gagal preflight")
	}
	msg := err.Error()
	if !strings.Contains(msg, "File utama Flask tidak ditemukan") ||
		!strings.Contains(msg, "contoh_llm.py") || strings.Contains(msg, "exit status") {
		t.Fatalf("diagnosis tidak ramah: %q", msg)
	}

	// Perintah manual menunjuk file hilang: diagnosis + daftar file.
	root2 := t.TempDir()
	write(t, filepath.Join(root2, "suara.py"), "print(1)\n")
	_, err = resolveStart(Project{Name: "Y", Kind: "custom", RootPath: root2, Command: "python app.py"}, 8301)
	if err == nil || !strings.Contains(err.Error(), "app.py") ||
		!strings.Contains(err.Error(), "suara.py") {
		t.Fatalf("diagnosis file hilang salah: %v", err)
	}
}

func TestDiagnoseLogMapping(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "suara_tts.py"), "from flask import Flask\napp=Flask(__name__)\n")
	p := Project{Name: "Suara Ku", Kind: "flask", RootPath: root}
	cases := []struct {
		log  string
		want string
	}{
		{`C:\Python312\python.exe: can't open file 'D:\Koding Tugas\Suara Ku\app.py': [Errno 2] No such file or directory`, "suara_tts.py"},
		{"ModuleNotFoundError: No module named 'gtts'", "Install Dependensi"},
		{"OSError: [Errno 98] Address already in use", "sudah digunakan program lain"},
		{"OSError: [WinError 10048] Only one usage of each socket address is normally permitted", "sudah digunakan program lain"},
		{"  File \"suara_tts.py\", line 7\nSyntaxError: invalid syntax", "kesalahan sintaks"},
		{"'python' is not recognized as an internal or external command", "Add python.exe to PATH"},
		{"'npm' is not recognized as an internal or external command", "nodejs.org"},
		{"Permission denied: '/root/rahasia'", "Akses ditolak"},
		{"Error: Could not import 'suara_tts'.", "variabel aplikasi"},
	}
	for _, c := range cases {
		diag, fatal := diagnoseLog([]string{c.log}, p)
		if !fatal || !strings.Contains(diag, c.want) {
			t.Errorf("log %q -> diag %q fatal=%v, mau mengandung %q", c.log, diag, fatal, c.want)
		}
		if strings.Contains(diag, "exit status") {
			t.Errorf("diagnosis masih mentah: %q", diag)
		}
	}
}

func TestChoosePythonWindows(t *testing.T) {
	look := func(m map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if p, ok := m[name]; ok {
				return p, nil
			}
			return "", exec.ErrNotFound
		}
	}
	// py launcher didahulukan.
	interp, ok := choosePythonInterpreter("windows", look(map[string]string{
		"py":     `C:\Windows\py.exe`,
		"python": `C:\Users\x\AppData\Local\Microsoft\WindowsApps\python.exe`,
	}), "")
	if !ok || len(interp.Argv) != 2 || interp.Argv[1] != "-3" || interp.Stub {
		t.Fatalf("py -3 harus dipilih: %+v", interp)
	}
	// Stub Store dihindari bila ada python asli.
	interp, ok = choosePythonInterpreter("windows", look(map[string]string{
		"python":  `C:\Users\x\AppData\Local\Microsoft\WindowsApps\python.exe`,
		"python3": `C:\Python312\python.exe`,
	}), "")
	if !ok || interp.Stub || !strings.Contains(interp.Argv[0], "Python312") {
		t.Fatalf("python asli harus dipilih: %+v", interp)
	}
	// Hanya stub: dipakai terakhir + ditandai.
	interp, ok = choosePythonInterpreter("windows", look(map[string]string{
		"python": `C:\Users\x\AppData\Local\Microsoft\WindowsApps\python.exe`,
	}), "")
	if !ok || !interp.Stub {
		t.Fatalf("stub harus ditandai: %+v ok=%v", interp, ok)
	}
	// venv menang atas segalanya; tidak ada apa-apa = tidak ketemu.
	interp, ok = choosePythonInterpreter("windows", look(nil), `D:\Koding Tugas\Suara Ku\.venv\Scripts\python.exe`)
	if !ok || !interp.Venv {
		t.Fatalf("venv harus menang: %+v", interp)
	}
	if _, ok = choosePythonInterpreter("windows", look(nil), ""); ok {
		t.Fatal("tanpa interpreter harus tidak ketemu")
	}
}

func TestTunnelWaitsForHealthyProject(t *testing.T) {
	a := testApp(t)
	_ = a.store.update(func(cfg *Config) error {
		cfg.Settings.TunnelMode = "quick"
		cfg.Settings.MultiTunnel = true
		return nil
	})
	// Proyek error preflight: publik "menunggu", bukan "gagal".
	root := t.TempDir()
	write(t, filepath.Join(root, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root, "contoh_llm.py"), "print('contoh')\n")
	bad := addProject(t, a, Project{Name: "Bad", Alias: "bad", Kind: "flask", RootPath: root})
	if err := a.runner.start(bad); err == nil {
		t.Fatal("start proyek tanpa entry harus gagal")
	}
	snap := a.runner.snapshotFor(bad)
	if snap["status"] != "error" || snap["tunnelStatus"] != "menunggu" {
		t.Fatalf("snapshot error/menunggu salah: %v", snap)
	}
	if diag, _ := snap["diagnosis"].(string); !strings.Contains(diag, "File utama Flask tidak ditemukan") {
		t.Fatalf("diagnosis snapshot salah: %q", diag)
	}
	if tail, _ := snap["logTail"].([]string); len(tail) == 0 {
		t.Fatal("logTail kosong")
	}

	// Proyek jalan tapi belum listening: publik tetap menunggu.
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 tidak ada")
	}
	slow := addProject(t, a, Project{Name: "Slow", Alias: "slow", Kind: "custom", RootPath: root,
		Command: "python3 -c \"import time; time.sleep(30)\""})
	if err := a.runner.start(slow); err != nil {
		t.Fatal(err)
	}
	defer a.runner.stop(slow.ID)
	time.Sleep(600 * time.Millisecond)
	snap = a.runner.snapshotFor(slow)
	if snap["tunnelStatus"] != "menunggu" {
		t.Fatalf("tunnel proyek belum listening harus menunggu: %v", snap["tunnelStatus"])
	}
}

func TestFlaskStartEndToEndSpacedPath(t *testing.T) {
	a := testApp(t)
	root := filepath.Join(t.TempDir(), "Koding Tugas", "Suara Ku")
	write(t, filepath.Join(root, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root, "suara_tts.py"),
		"from flask import Flask\napp = Flask(__name__)\n")
	write(t, filepath.Join(root, "contoh_llm.py"), "print('contoh')\n")
	fakeFlaskPackage(t, root)
	makeVenv(t, root)

	p := addProject(t, a, Project{Name: "Suara Ku", Alias: "suara-ku", Kind: "flask", RootPath: root})
	if err := a.runner.start(p); err != nil {
		t.Fatalf("start flask suara_tts gagal: %v; log=%v", err, a.runner.get(p.ID).logs.all())
	}
	defer a.runner.stop(p.ID)
	port := a.runner.runningPort(p.ID)
	deadline := time.Now().Add(10 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if strings.Contains(string(body), "halo dari suara_tts") {
				ok = true
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("flask tidak melayani di port %d; log=%v", port, a.runner.get(p.ID).logs.all())
	}
	// Lewat gateway alias.
	gwPort := freePort()
	if err := a.gateway.start(gwPort); err != nil {
		t.Fatal(err)
	}
	defer a.gateway.stop()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/suara-ku/", gwPort))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "halo dari suara_tts") {
		t.Fatalf("gateway alias gagal: %s", body)
	}
	snap := a.runner.snapshotFor(p)
	if detail, _ := snap["detail"].(string); !strings.Contains(detail, "suara_tts.py") ||
		!strings.Contains(detail, ".venv") {
		t.Fatalf("detail snapshot salah: %q", detail)
	}
}

func TestDepsPlanAndInstall(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "requirements.txt"), "")
	write(t, filepath.Join(root, "suara_tts.py"), "from flask import Flask\napp=Flask(__name__)\n")
	plan, err := depsPlanFor(Project{Kind: "flask", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(plan.Argv, " ")
	if !strings.Contains(joined, "-m pip install -r") || !strings.Contains(joined, "requirements.txt") {
		t.Fatalf("plan pip salah: %q", joined)
	}
	// Tanpa requirements: pip install flask.
	root2 := t.TempDir()
	write(t, filepath.Join(root2, "app.py"), "from flask import Flask\napp=Flask(__name__)\n")
	plan, err = depsPlanFor(Project{Kind: "flask", RootPath: root2})
	if err != nil || !strings.Contains(strings.Join(plan.Argv, " "), "pip install flask") {
		t.Fatalf("plan flask tanpa requirements salah: %v %v", plan.Argv, err)
	}
	if !depsInstallable(Project{Kind: "flask", RootPath: root}) ||
		depsInstallable(Project{Kind: "static", RootPath: root2}) {
		t.Fatal("depsInstallable salah")
	}

	// Install sungguhan requirements kosong ke venv proyek (offline).
	if out, err := exec.Command("python3", "-m", "venv", filepath.Join(root, ".venv")).CombinedOutput(); err != nil {
		t.Skipf("venv tidak bisa dibuat: %v %s", err, out)
	}
	a := testApp(t)
	p := addProject(t, a, Project{Name: "Deps", Alias: "deps", Kind: "flask", RootPath: root})
	if err := a.runner.installDeps(p); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		snap := a.runner.snapshotFor(p)
		if installing, _ := snap["installing"].(bool); !installing {
			if status, _ := snap["installStatus"].(string); strings.Contains(status, "terinstall") {
				return
			} else if status != "" && !strings.Contains(status, "Menginstall") {
				t.Fatalf("install status=%q log=%v", status, a.runner.get(p.ID).logs.all())
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("install dependensi tidak selesai; log=%v", a.runner.get(p.ID).logs.all())
}
