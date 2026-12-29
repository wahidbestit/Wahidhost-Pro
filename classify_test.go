package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitStatus(t *testing.T, a *app, p Project, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		snap := a.runner.snapshotFor(p)
		if snap["status"] == want {
			return snap
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("status tidak jadi %q; snapshot=%v log=%v", want,
		a.runner.snapshotFor(p), a.runner.get(p.ID).logs.all())
	return nil
}

// Fixture persis kasus pengguna v3.0.2: folder ber-spasi, .venv,
// requirements berisi flask, suara_tts.py menunggu input(), dan
// contoh_llm.py. Harus terklasifikasi CLI, bukan Flask.
func TestCLISuaraKuExact(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Koding Tugas", "Suara Ku")
	write(t, filepath.Join(root, "requirements.txt"), "flask\ngTTS\n")
	write(t, filepath.Join(root, "suara_tts.py"),
		"teks = input(\"Masukkan teks: \")\nprint(\"mengubah:\", teks)\n")
	write(t, filepath.Join(root, "contoh_llm.py"), "print('contoh saja')\n")
	makeVenv(t, root)

	d := detectProject(root)
	if d.Kind != "cli" || d.Label != "Program Terminal (CLI)" || d.Entry != "suara_tts.py" {
		t.Fatalf("deteksi CLI salah: kind=%q label=%q entry=%q note=%q", d.Kind, d.Label, d.Entry, d.Note)
	}
	if !d.Interactive || !d.OneShot || !strings.Contains(d.Warning, "menunggu ketikan di terminal") ||
		!strings.Contains(d.Warning, "tidak bisa diberi URL LAN/publik/tunnel") {
		t.Fatalf("peringatan CLI salah: %+v", d)
	}
	if strings.Contains(d.Command, "-m flask") || !strings.Contains(d.Command, "suara_tts.py") {
		t.Fatalf("perintah CLI salah: %q", d.Command)
	}

	// Config lama tersimpan "flask" sembuh jadi CLI saat Start,
	// tanpa spawn proses berulang / tunnel / auto-restart.
	a := testApp(t)
	p := addProject(t, a, Project{Name: "Suara Ku", Alias: "suara-ku", Kind: "flask", RootPath: root})
	if err := a.runner.start(p); err != nil {
		t.Fatal(err)
	}
	snap := a.runner.snapshotFor(p)
	if snap["status"] != "cli" || snap["tunnelStatus"] != "mati" || snap["pid"] != 0 ||
		snap["restarts"] != 0 {
		t.Fatalf("snapshot CLI salah: %v", snap)
	}
	if diag, _ := snap["diagnosis"].(string); !strings.Contains(diag, "program terminal") {
		t.Fatalf("diagnosis CLI salah: %q", diag)
	}
	stored, _ := a.store.project(p.ID)
	if stored.Kind != "cli" {
		t.Fatalf("jenis tersimpan harus sembuh jadi cli, dapat %q", stored.Kind)
	}

	// Jalankan Sekali: stdin tertutup -> prompt tampil di log lalu
	// EOF, status kembali Program CLI, tidak menggantung.
	p.Kind = "cli"
	if err := a.runner.runOnce(p); err != nil {
		t.Fatal(err)
	}
	snap = waitStatus(t, a, p, "cli")
	logs := strings.Join(a.runner.get(p.ID).logs.all(), "\n")
	if !strings.Contains(logs, "Masukkan teks:") {
		t.Fatalf("prompt tidak masuk log: %s", logs)
	}
	if diag, _ := snap["diagnosis"].(string); !strings.Contains(diag, "EOFError") {
		t.Fatalf("diagnosis run-once harus EOFError: %q log=%s", diag, logs)
	}
	if snap["restarts"] != 0 || snap["tunnelStatus"] != "mati" {
		t.Fatalf("run-once tidak boleh restart/tunnel: %v", snap)
	}
}

func TestFlaskFastAPIWithInputStillWeb(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root, "app.py"),
		"from flask import Flask\napp = Flask(__name__)\n\ndef tanya():\n    return input('nama? ')\n")
	d := detectProject(root)
	if d.Kind != "flask" || !strings.Contains(d.Note, "pola server web") {
		t.Fatalf("Flask+input harus tetap Flask: kind=%q note=%q", d.Kind, d.Note)
	}
	root2 := t.TempDir()
	write(t, filepath.Join(root2, "main.py"),
		"from fastapi import FastAPI\napp = FastAPI()\n")
	if d2 := detectProject(root2); d2.Kind != "fastapi" {
		t.Fatalf("FastAPI salah: %q", d2.Kind)
	}
	// Impor flask saja + input() tanpa Flask(...) = CLI.
	root3 := t.TempDir()
	write(t, filepath.Join(root3, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root3, "tts.py"),
		"import flask\nteks = input('Masukkan teks: ')\nprint(teks)\n")
	if d3 := detectProject(root3); d3.Kind != "cli" {
		t.Fatalf("import flask+input harus CLI: kind=%q note=%q", d3.Kind, d3.Note)
	}
}

func TestScriptOnceDone(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 tidak ada")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "requirements.txt"), "")
	write(t, filepath.Join(root, "halo.py"), "print('halo script selesai')\n")
	d := detectProject(root)
	if d.Kind != "script" || d.Label != "Script Sekali Jalan" || !d.OneShot {
		t.Fatalf("deteksi script salah: %+v", d)
	}
	a := testApp(t)
	p := addProject(t, a, Project{Name: "Halo", Alias: "halo", Kind: "script", RootPath: root})
	if err := a.runner.start(p); err != nil {
		t.Fatal(err)
	}
	snap := waitStatus(t, a, p, "done")
	if snap["exitCode"] != 0 || snap["tunnelStatus"] != "mati" || snap["port"] != 0 {
		t.Fatalf("snapshot script selesai salah: %v", snap)
	}
	if diag, _ := snap["diagnosis"].(string); !strings.Contains(diag, "Selesai (exit 0)") {
		t.Fatalf("pesan selesai salah: %q", diag)
	}
	logs := strings.Join(a.runner.get(p.ID).logs.all(), "\n")
	if !strings.Contains(logs, "halo script selesai") {
		t.Fatalf("output script tidak masuk log: %s", logs)
	}
}

func TestNodePHPGoCLIClassification(t *testing.T) {
	base := t.TempDir()
	cases := []struct {
		dir, kind string
		files     map[string]string
	}{
		{"nodecli", "cli", map[string]string{
			"package.json": `{"scripts":{"start":"node index.js"}}`,
			"index.js":     "const readline=require('readline');const rl=readline.createInterface({input:process.stdin});rl.question('teks? ',a=>console.log(a));\n",
		}},
		{"nodescript", "script", map[string]string{
			"package.json": `{"scripts":{"start":"node index.js"}}`,
			"index.js":     "console.log('halo');\n",
		}},
		{"nodeweb", "node", map[string]string{
			"package.json": `{"scripts":{"start":"node server.js"},"dependencies":{"express":"^5"}}`,
			"server.js":    "const express=require('express');const app=express();app.listen(process.env.PORT);\n",
		}},
		{"phpcli", "cli", map[string]string{
			"suara.php": "<?php echo 'Masukkan teks: '; $teks = fgets(STDIN); echo $teks;\n",
		}},
		{"phpindexcli", "cli", map[string]string{
			"index.php": "<?php $teks = readline('Masukkan teks: '); echo $teks;\n",
		}},
		{"phpweb", "php", map[string]string{
			"index.php": "<?php echo $_GET['nama'] ?? 'halo';\n",
		}},
		{"phpscript", "script", map[string]string{
			"halo.php": "<?php echo \"halo\\n\";\n",
		}},
		{"gocli", "cli", map[string]string{
			"go.mod":  "module x\n",
			"main.go": "package main\nimport \"fmt\"\nfunc main(){ var s string; fmt.Print(\"teks: \"); fmt.Scanln(&s); fmt.Println(s) }\n",
		}},
		{"goscript", "script", map[string]string{
			"go.mod":  "module x\n",
			"main.go": "package main\nimport \"fmt\"\nfunc main(){ fmt.Println(\"halo\") }\n",
		}},
		{"goweb", "go", map[string]string{
			"go.mod":  "module x\n",
			"main.go": "package main\nimport \"net/http\"\nfunc main(){ http.ListenAndServe(\":8080\", nil) }\n",
		}},
	}
	for _, c := range cases {
		root := filepath.Join(base, c.dir)
		for f, content := range c.files {
			write(t, filepath.Join(root, f), content)
		}
		d := detectProject(root)
		if d.Kind != c.kind {
			t.Errorf("%s: kind=%q mau %q (label=%q note=%q)", c.dir, d.Kind, c.kind, d.Label, d.Note)
		}
		if c.kind == "cli" && !strings.Contains(d.Warning, "tidak bisa diberi URL") {
			t.Errorf("%s: peringatan CLI hilang: %q", c.dir, d.Warning)
		}
	}
}

func TestDiagnoseEOFHealAndQuickDeath(t *testing.T) {
	diag, fatal := diagnoseLog([]string{
		"Masukkan teks:",
		"Traceback (most recent call last):",
		"EOFError: EOF when reading a line",
	}, Project{Name: "Suara Ku", Kind: "flask"})
	if !fatal || !strings.Contains(diag, "program terminal (CLI)") || !strings.Contains(diag, "EOFError") {
		t.Fatalf("diagnosis EOF salah: %q fatal=%v", diag, fatal)
	}

	root := filepath.Join(t.TempDir(), "Suara Ku")
	write(t, filepath.Join(root, "requirements.txt"), "flask\n")
	write(t, filepath.Join(root, "suara_tts.py"), "input('Masukkan teks: ')\n")
	healed, det, changed := healProjectKind(Project{Kind: "flask", RootPath: root})
	if !changed || healed.Kind != "cli" || det.Entry != "suara_tts.py" {
		t.Fatalf("heal flask->cli gagal: %+v det=%+v changed=%v", healed, det, changed)
	}
	// Perintah manual bebas dihormati.
	_, _, changed = healProjectKind(Project{Kind: "flask", RootPath: root, Command: "python server_lain.py"})
	if changed {
		t.Fatal("perintah manual bebas tidak boleh disembuhkan paksa")
	}
	// Perintah manual menunjuk entry CLI yang sama ikut sembuh.
	healed, _, changed = healProjectKind(Project{Kind: "flask", RootPath: root, Command: "python suara_tts.py"})
	if !changed || healed.Kind != "cli" {
		t.Fatalf("heal perintah entry CLI gagal: %+v changed=%v", healed, changed)
	}

	// Jaring pengaman runtime: mati cepat tanpa listening, tanpa
	// diagnosis lain -> status Program CLI, tanpa auto-restart.
	a := testApp(t)
	p := addProject(t, a, Project{Name: "Cepat", Alias: "cepat", Kind: "custom",
		RootPath: root, Command: `python3 -c "import sys; sys.exit(3)"`})
	if err := a.runner.start(p); err != nil {
		t.Fatal(err)
	}
	snap := waitStatus(t, a, p, "cli")
	if snap["restarts"] != 0 {
		t.Fatalf("mati cepat tidak boleh auto-restart: %v", snap)
	}
	if diag, _ := snap["diagnosis"].(string); !strings.Contains(diag, "berhenti cepat sebelum membuka port") {
		t.Fatalf("diagnosis mati cepat salah: %q", diag)
	}
}

// Jendela konsol Windows: flag CREATE_NO_WINDOW terpasang dan semua
// jalur spawn anak melewati prepareCmd (di Linux terbukti lewat
// SysProcAttr process-group; di Windows prepareCmd memasang
// HideWindow + CreationFlags CREATE_NO_WINDOW).
func TestHiddenWindowFlags(t *testing.T) {
	if createNoWindowFlag != 0x08000000 || hiddenWindowCreationFlags() != createNoWindowFlag {
		t.Fatalf("flag CREATE_NO_WINDOW salah: %#x", hiddenWindowCreationFlags())
	}
	cmd := cloudflaredCmd("cloudflared", "tunnel", "--no-autoupdate", "--url", "http://127.0.0.1:8000")
	if cmd.SysProcAttr == nil {
		t.Fatal("cloudflaredCmd harus memasang SysProcAttr (prepareCmd) agar jendela konsol tersembunyi di Windows")
	}
	if cmd.Stdin != nil {
		t.Fatal("cloudflared stdin harus tertutup")
	}
	shell := shellCommand("echo halo")
	if shell.SysProcAttr == nil {
		t.Fatal("shellCommand harus memasang SysProcAttr")
	}
	plain := exec.Command("echo", "halo")
	prepareCmd(plain)
	if plain.SysProcAttr == nil {
		t.Fatal("prepareCmd harus memasang SysProcAttr")
	}
}
