package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakePlatform struct {
	shortcuts  []string
	registered []RegEntry
	unregister bool
	launched   string
	removedDir string
}

func (f *fakePlatform) CreateShortcut(linkPath, target, workDir, description string) error {
	f.shortcuts = append(f.shortcuts, linkPath+" -> "+target)
	return nil
}
func (f *fakePlatform) RegisterUninstall(entries []RegEntry) error {
	f.registered = entries
	return nil
}
func (f *fakePlatform) UnregisterUninstall() error { f.unregister = true; return nil }
func (f *fakePlatform) Launch(exePath string) error {
	f.launched = exePath
	return nil
}
func (f *fakePlatform) ScheduleRemoveDir(dir string) error {
	f.removedDir = dir
	return os.RemoveAll(dir) // tiruan penghapusan tertunda
}

func testOpts(t *testing.T) Options {
	t.Helper()
	home := t.TempDir()
	return Options{
		Desktop: true, StartMenu: true, RunAfter: false,
		HomeDir:         home,
		AppDataDir:      filepath.Join(home, "AppData", "Roaming"),
		LocalAppDataDir: filepath.Join(home, "AppData", "Local"),
		SkipStop:        true,
	}
}

func TestParseArgs(t *testing.T) {
	opts, err := ParseArgs([]string{"/S", "/autostart", "/nodesktop"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Silent || !opts.Autostart || !opts.AutostartSet || opts.Desktop || !opts.StartMenu {
		t.Fatalf("hasil parse salah: %+v", opts)
	}
	if opts.RunAfter {
		t.Fatal("mode senyap tanpa /run tidak boleh menjalankan aplikasi")
	}
	opts, err = ParseArgs([]string{"-silent", "-run", `-dir=C:\Program Saya\WahidHostPro`})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Silent || !opts.RunAfter || opts.InstallDir != `C:\Program Saya\WahidHostPro` {
		t.Fatalf("hasil parse salah: %+v", opts)
	}
	opts, err = ParseArgs([]string{"/uninstall", "/S", "/purgedata"})
	if err != nil || !opts.Uninstall || !opts.PurgeData {
		t.Fatalf("uninstall parse salah: %+v %v", opts, err)
	}
	if _, err := ParseArgs([]string{"/ngawur"}); err == nil {
		t.Fatal("argumen tidak dikenal harus error")
	}
	// Tanpa argumen: bawaan UI.
	opts, _ = ParseArgs(nil)
	if opts.Silent || !opts.Desktop || !opts.StartMenu || !opts.RunAfter || opts.AutostartSet {
		t.Fatalf("bawaan salah: %+v", opts)
	}
}

func TestInstallWritesFilesShortcutsRegistry(t *testing.T) {
	opts := testOpts(t)
	opts.Autostart, opts.AutostartSet = true, true
	plat := &fakePlatform{}
	payload := Payload{AppExe: []byte("MZ-app"), Uninstaller: []byte("MZ-uninstall")}
	res, err := Install(opts, payload, plat)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(opts.LocalAppDataDir, "Programs", "WahidHostPro")
	if res.InstallDir != wantDir {
		t.Fatalf("dir = %s, mau %s", res.InstallDir, wantDir)
	}
	for _, name := range []string{AppExeName, UninstallName} {
		if _, err := os.Stat(filepath.Join(wantDir, name)); err != nil {
			t.Fatalf("file %s tidak ada: %v", name, err)
		}
	}
	if len(plat.shortcuts) != 2 {
		t.Fatalf("shortcut = %v, mau 2", plat.shortcuts)
	}
	// Entri registry lengkap.
	byName := map[string]RegEntry{}
	for _, e := range plat.registered {
		byName[e.Name] = e
	}
	for _, name := range []string{"DisplayName", "DisplayVersion", "Publisher", "UninstallString", "DisplayIcon", "InstallLocation"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("entri registry %s hilang", name)
		}
	}
	if byName["DisplayVersion"].Value != Version ||
		!strings.Contains(byName["UninstallString"].Value, UninstallName) ||
		!strings.Contains(byName["DisplayIcon"].Value, AppExeName) {
		t.Fatalf("entri registry salah: %+v", byName)
	}
	// Autostart tertulis dan menunjuk exe hasil install.
	bat, err := os.ReadFile(opts.AutostartPath())
	if err != nil || !strings.Contains(string(bat), res.ExePath) {
		t.Fatalf("autostart salah: %v %q", err, bat)
	}
}

func TestInstallOverwriteKeepsData(t *testing.T) {
	opts := testOpts(t)
	// Data pengguna yang sudah ada sebelum install ulang.
	if err := os.MkdirAll(opts.DataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(opts.DataDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(`{"proyek":"saya"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	plat := &fakePlatform{}
	if _, err := Install(opts, Payload{AppExe: []byte("MZ-v1")}, plat); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(opts, Payload{AppExe: []byte("MZ-v2")}, plat); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil || string(data) != `{"proyek":"saya"}` {
		t.Fatalf("config pengguna berubah/hilang: %v %q", err, data)
	}
	exe, _ := os.ReadFile(filepath.Join(opts.InstallDirResolved(), AppExeName))
	if string(exe) != "MZ-v2" {
		t.Fatalf("exe tidak tertimpa versi baru: %q", exe)
	}
}

func TestUninstallKeepsDataUnlessPurge(t *testing.T) {
	opts := testOpts(t)
	opts.Autostart, opts.AutostartSet = true, true
	plat := &fakePlatform{}
	if _, err := Install(opts, Payload{AppExe: []byte("MZ"), Uninstaller: []byte("MZ")}, plat); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(opts.DataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(opts.DataDir(), "config.json")
	_ = os.WriteFile(configPath, []byte("{}"), 0o644)
	// Shortcut sungguhan di disk agar penghapusannya terverifikasi.
	for _, p := range []string{opts.DesktopShortcut(), opts.StartMenuShortcut()} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("lnk"), 0o644)
	}

	if _, err := Uninstall(opts, plat); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(opts.InstallDirResolved()); !os.IsNotExist(err) {
		t.Fatal("folder install harus terhapus")
	}
	if _, err := os.Stat(configPath); err != nil {
		t.Fatal("data pengguna harus tetap ada tanpa /purgedata")
	}
	if !plat.unregister {
		t.Fatal("entri registry harus dihapus")
	}
	for _, p := range []string{opts.DesktopShortcut(), opts.StartMenuShortcut(), opts.AutostartPath()} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s harus terhapus", p)
		}
	}

	// Dengan purge: data ikut hilang.
	opts.PurgeData = true
	if _, err := Install(opts, Payload{AppExe: []byte("MZ")}, plat); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(opts, plat); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(opts.DataDir()); !os.IsNotExist(err) {
		t.Fatal("data pengguna harus terhapus dengan /purgedata")
	}
}

func TestUninstallGuardRefusesWrongDir(t *testing.T) {
	opts := testOpts(t)
	opts.InstallDir = opts.HomeDir
	if _, err := Uninstall(opts, &fakePlatform{}); err == nil {
		t.Fatal("uninstall folder home harus ditolak")
	}
	opts.InstallDir = filepath.Join(opts.HomeDir, "folder-acak")
	_ = os.MkdirAll(opts.InstallDir, 0o755)
	if _, err := Uninstall(opts, &fakePlatform{}); err == nil {
		t.Fatal("uninstall folder tanpa exe WahidHost Pro harus ditolak")
	}
}
