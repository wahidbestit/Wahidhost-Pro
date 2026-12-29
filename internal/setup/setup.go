// Package setup berisi logika bersama installer & uninstaller WahidHost Pro:
// parsing argumen, penulisan file install, shortcut, registry uninstall,
// autostart, dan penghentian instance lama. Aksi khusus Windows berada di
// balik interface Platform agar logika murninya bisa diuji di Linux.
package setup

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	AppName       = "WahidHost Pro"
	AppID         = "wahidhost-pro"
	Version       = "3.0.3"
	AppExeName    = "WahidHost-Pro.exe"
	UninstallName = "Uninstall.exe"
	DirName       = "WahidHostPro"
	AdminPort     = 47831
	Publisher     = "Wahid"
	RegistryKey   = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\WahidHostPro`
	ShortcutName  = "WahidHost Pro.lnk"
	AutostartName = "WahidHostPro.bat" // sama dengan yang dipakai aplikasi
	Description   = "WahidHost Pro - Hosting Multi-Proyek dari PC Windows"
)

type Options struct {
	Silent     bool
	Desktop    bool
	StartMenu  bool
	Autostart  bool
	RunAfter   bool
	Uninstall  bool
	PurgeData  bool
	InstallDir string

	// Eksplisit tidaknya pilihan (agar mode senyap tanpa flag tidak
	// mengubah pengaturan yang sudah ada).
	AutostartSet bool
	RunSet       bool

	// Override untuk pengujian; kosong = ambil dari environment.
	HomeDir         string
	AppDataDir      string
	LocalAppDataDir string
	SkipStop        bool // pengujian: jangan sentuh port aplikasi
}

func DefaultOptions() Options {
	return Options{Desktop: true, StartMenu: true, RunAfter: true}
}

const Usage = `Penggunaan WahidHost-Pro-Setup.exe:
  (tanpa argumen)     buka jendela instalasi di browser
  /S atau -silent     instal senyap (tanpa jendela), untuk pemasangan massal
  /desktop            buat shortcut Desktop (bawaan: ya)
  /nodesktop          tanpa shortcut Desktop
  /startmenu          buat shortcut Start Menu (bawaan: ya)
  /nostartmenu        tanpa shortcut Start Menu
  /autostart          jalankan otomatis saat login Windows
  /noautostart        matikan jalankan otomatis saat login
  /run                jalankan aplikasi setelah instalasi
  /norun              jangan jalankan aplikasi setelah instalasi
  /dir="C:\Folder"    lokasi install (bawaan: %LOCALAPPDATA%\Programs\WahidHostPro)
  /uninstall          mode uninstall
  /purgedata          saat uninstall, sekalian hapus data/config pengguna
Bentuk -nama dan -nama=true/false juga diterima.`

// ParseArgs menerima gaya /flag (Windows) maupun -flag.
func ParseArgs(args []string) (Options, error) {
	opts := DefaultOptions()
	boolFlag := func(name, val string, hasVal bool) (bool, error) {
		if !hasVal {
			return true, nil
		}
		b, err := strconv.ParseBool(val)
		if err != nil {
			return false, fmt.Errorf("nilai tidak valid untuk /%s: %q", name, val)
		}
		return b, nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name := strings.TrimLeft(arg, "/-")
		val, hasVal := "", false
		if j := strings.Index(name, "="); j >= 0 {
			val, name, hasVal = name[j+1:], name[:j], true
		}
		name = strings.ToLower(name)
		set := func(dst *bool) error {
			b, err := boolFlag(name, val, hasVal)
			if err == nil {
				*dst = b
			}
			return err
		}
		var err error
		switch name {
		case "s", "silent", "verysilent", "quiet":
			err = set(&opts.Silent)
		case "desktop":
			err = set(&opts.Desktop)
		case "nodesktop":
			opts.Desktop = false
		case "startmenu":
			err = set(&opts.StartMenu)
		case "nostartmenu":
			opts.StartMenu = false
		case "autostart":
			err = set(&opts.Autostart)
			opts.AutostartSet = true
		case "noautostart":
			opts.Autostart, opts.AutostartSet = false, true
		case "run":
			err = set(&opts.RunAfter)
			opts.RunSet = true
		case "norun":
			opts.RunAfter, opts.RunSet = false, true
		case "uninstall":
			err = set(&opts.Uninstall)
		case "purgedata":
			err = set(&opts.PurgeData)
		case "dir":
			if !hasVal {
				if i+1 >= len(args) {
					return opts, fmt.Errorf("/dir butuh nilai folder")
				}
				i++
				val = args[i]
			}
			opts.InstallDir = val
		case "help", "h", "?":
			return opts, fmt.Errorf("%s", Usage)
		default:
			return opts, fmt.Errorf("argumen tidak dikenal: %s\n\n%s", arg, Usage)
		}
		if err != nil {
			return opts, err
		}
	}
	// Instal senyap tidak membuka aplikasi kecuali diminta eksplisit.
	if opts.Silent && !opts.RunSet {
		opts.RunAfter = false
	}
	return opts, nil
}

func (o Options) home() string {
	if o.HomeDir != "" {
		return o.HomeDir
	}
	h, _ := os.UserHomeDir()
	return h
}

func (o Options) appData() string {
	if o.AppDataDir != "" {
		return o.AppDataDir
	}
	if v := os.Getenv("APPDATA"); v != "" {
		return v
	}
	return filepath.Join(o.home(), "AppData", "Roaming")
}

func (o Options) localAppData() string {
	if o.LocalAppDataDir != "" {
		return o.LocalAppDataDir
	}
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return v
	}
	return filepath.Join(o.home(), "AppData", "Local")
}

// InstallDirResolved: per-pengguna, tanpa hak Administrator.
func (o Options) InstallDirResolved() string {
	if o.InstallDir != "" {
		return o.InstallDir
	}
	return filepath.Join(o.localAppData(), "Programs", DirName)
}

// DataDir adalah folder config/proyek/token pengguna. Installer tidak
// menyentuhnya; uninstall hanya menghapusnya bila PurgeData dipilih.
func (o Options) DataDir() string {
	if o.AppDataDir == "" {
		if v := os.Getenv("WAHIDHOST_DATA_DIR"); v != "" {
			return v
		}
	}
	return filepath.Join(o.appData(), DirName)
}

func (o Options) DesktopShortcut() string {
	return filepath.Join(o.home(), "Desktop", ShortcutName)
}

func (o Options) StartMenuShortcut() string {
	return filepath.Join(o.appData(), "Microsoft", "Windows", "Start Menu", "Programs", ShortcutName)
}

func (o Options) AutostartPath() string {
	return filepath.Join(o.appData(), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", AutostartName)
}

// AutostartBatContent sama dengan yang ditulis aplikasi sendiri, agar
// centang autostart di installer dan di Pengaturan aplikasi konsisten.
func AutostartBatContent(exePath string) string {
	return "@echo off\r\nstart \"\" \"" + exePath + "\"\r\n"
}

type RegEntry struct {
	Name  string
	Value string
	Dword bool
}

// RegistryEntries: entri "Apps & features" per-pengguna (HKCU).
func RegistryEntries(dir string, estimatedSizeKB int) []RegEntry {
	uninstall := filepath.Join(dir, UninstallName)
	return []RegEntry{
		{"DisplayName", AppName, false},
		{"DisplayVersion", Version, false},
		{"Publisher", Publisher, false},
		{"InstallLocation", dir, false},
		{"UninstallString", `"` + uninstall + `"`, false},
		{"QuietUninstallString", `"` + uninstall + `" /S`, false},
		{"DisplayIcon", filepath.Join(dir, AppExeName) + ",0", false},
		{"EstimatedSize", strconv.Itoa(estimatedSizeKB), true},
		{"NoModify", "1", true},
		{"NoRepair", "1", true},
	}
}

// Platform: aksi yang hanya ada di Windows.
type Platform interface {
	CreateShortcut(linkPath, target, workDir, description string) error
	RegisterUninstall(entries []RegEntry) error
	UnregisterUninstall() error
	Launch(exePath string) error
	// ScheduleRemoveDir menghapus folder install setelah proses ini keluar
	// (uninstaller tidak bisa menghapus dirinya sendiri saat masih jalan).
	ScheduleRemoveDir(dir string) error
}

type Payload struct {
	AppExe      []byte
	Uninstaller []byte
}

type Result struct {
	InstallDir string
	ExePath    string
	Warnings   []string
}

func writeFileRetry(path string, data []byte) error {
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = os.WriteFile(path, data, 0o755); err == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return err
}

// Install menulis aplikasi + uninstaller, shortcut, autostart, dan entri
// uninstall. Menimpa versi lama aman: instance lama diminta berhenti dulu,
// folder data pengguna tidak disentuh.
func Install(opts Options, payload Payload, plat Platform) (Result, error) {
	dir := opts.InstallDirResolved()
	res := Result{InstallDir: dir, ExePath: filepath.Join(dir, AppExeName)}
	if len(payload.AppExe) == 0 {
		return res, fmt.Errorf("payload aplikasi kosong")
	}
	if !opts.SkipStop {
		if err := StopRunningApp(AdminPort); err != nil {
			return res, err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, fmt.Errorf("gagal membuat folder install %s: %w", dir, err)
	}
	if err := writeFileRetry(res.ExePath, payload.AppExe); err != nil {
		return res, fmt.Errorf("gagal menulis %s.\n\nKemungkinan WahidHost Pro masih berjalan dan mengunci file itu. "+
			"Buka tab WahidHost Pro di browser, klik Keluar, lalu jalankan Setup lagi.\n\nDetail: %w", res.ExePath, err)
	}
	if len(payload.Uninstaller) > 0 {
		if err := writeFileRetry(filepath.Join(dir, UninstallName), payload.Uninstaller); err != nil {
			res.Warnings = append(res.Warnings, "uninstaller gagal ditulis: "+err.Error())
		}
	}
	// Shortcut: yang tidak dipilih dihapus agar hasil akhir sesuai pilihan.
	for _, sc := range []struct {
		want bool
		path string
	}{
		{opts.Desktop, opts.DesktopShortcut()},
		{opts.StartMenu, opts.StartMenuShortcut()},
	} {
		if sc.want {
			if err := plat.CreateShortcut(sc.path, res.ExePath, dir, Description); err != nil {
				res.Warnings = append(res.Warnings, "shortcut gagal dibuat ("+sc.path+"): "+err.Error())
			}
		} else {
			_ = os.Remove(sc.path)
		}
	}
	if opts.AutostartSet {
		if err := setAutostartFile(opts, res.ExePath, opts.Autostart); err != nil {
			res.Warnings = append(res.Warnings, "autostart gagal diatur: "+err.Error())
		}
	}
	sizeKB := (len(payload.AppExe) + len(payload.Uninstaller)) / 1024
	if err := plat.RegisterUninstall(RegistryEntries(dir, sizeKB)); err != nil {
		res.Warnings = append(res.Warnings, "pendaftaran uninstall gagal: "+err.Error())
	}
	if opts.RunAfter {
		if err := plat.Launch(res.ExePath); err != nil {
			res.Warnings = append(res.Warnings, "aplikasi gagal dijalankan otomatis: "+err.Error())
		}
	}
	return res, nil
}

func setAutostartFile(opts Options, exePath string, on bool) error {
	p := opts.AutostartPath()
	if !on {
		err := os.Remove(p)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(AutostartBatContent(exePath)), 0o644)
}

// Uninstall menghapus program, shortcut, autostart, dan entri registry.
// Data pengguna hanya dihapus bila PurgeData dipilih eksplisit.
func Uninstall(opts Options, plat Platform) (Result, error) {
	dir := opts.InstallDirResolved()
	res := Result{InstallDir: dir, ExePath: filepath.Join(dir, AppExeName)}
	if err := guardUninstallDir(dir, opts); err != nil {
		return res, err
	}
	if !opts.SkipStop {
		if err := StopRunningApp(AdminPort); err != nil {
			return res, err
		}
	}
	_ = os.Remove(opts.DesktopShortcut())
	_ = os.Remove(opts.StartMenuShortcut())
	_ = setAutostartFile(opts, res.ExePath, false)
	if err := plat.UnregisterUninstall(); err != nil {
		res.Warnings = append(res.Warnings, "entri registry gagal dihapus: "+err.Error())
	}
	if opts.PurgeData {
		if err := os.RemoveAll(opts.DataDir()); err != nil {
			res.Warnings = append(res.Warnings, "data pengguna gagal dihapus: "+err.Error())
		}
	}
	if err := plat.ScheduleRemoveDir(dir); err != nil {
		// Cadangan: hapus langsung (berhasil bila uninstaller tidak
		// sedang jalan dari folder itu).
		if err2 := os.RemoveAll(dir); err2 != nil {
			res.Warnings = append(res.Warnings, "folder install gagal dihapus: "+err2.Error())
		}
	}
	return res, nil
}

// guardUninstallDir mencegah penghapusan folder yang jelas bukan folder
// install WahidHost Pro (akar drive, folder home, folder data).
func guardUninstallDir(dir string, opts Options) error {
	clean := filepath.Clean(dir)
	if clean == filepath.Clean(opts.home()) || clean == filepath.Clean(opts.DataDir()) ||
		filepath.Dir(clean) == clean {
		return fmt.Errorf("folder %s bukan folder install WahidHost Pro, uninstall dibatalkan demi keamanan", dir)
	}
	if filepath.Base(clean) != DirName {
		// Folder custom boleh, asal berisi exe kita.
		if _, err := os.Stat(filepath.Join(clean, AppExeName)); err != nil {
			if _, err2 := os.Stat(filepath.Join(clean, UninstallName)); err2 != nil {
				return fmt.Errorf("folder %s tidak berisi WahidHost Pro, uninstall dibatalkan demi keamanan", dir)
			}
		}
	}
	return nil
}

// StopRunningApp meminta instance WahidHost Pro yang sedang berjalan
// berhenti lewat endpoint quit-nya sendiri, lalu menunggu port bebas.
// Port yang dipakai aplikasi lain tidak diganggu.
func StopRunningApp(port int) error {
	health, err := localRequest(port, "GET", "/api/health", "")
	if err != nil {
		return nil // tidak ada yang berjalan
	}
	if jsonStringField(health, "app") != AppID {
		return nil // aplikasi lain
	}
	runningVersion := jsonStringField(health, "version")
	_, _ = localRequest(port, "POST", "/api/quit", "{}")
	deadline := time.Now().Add(6 * time.Second)
	for {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			ln.Close()
			return nil
		}
		if time.Now().After(deadline) {
			shown := runningVersion
			if shown == "" {
				shown = "lama"
			}
			return fmt.Errorf("WahidHost Pro v%s yang sedang berjalan tidak mau berhenti.\n\n"+
				"Buka tab WahidHost Pro di browser, klik Keluar di kanan atas, lalu coba lagi.", shown)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// localRequest: HTTP sederhana tanpa net/http agar uninstaller tetap kecil.
func localRequest(port int, method, path, body string) (string, error) {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		method, path, len(body), body)
	data, err := io.ReadAll(io.LimitReader(conn, 64<<10))
	return string(data), err
}

func jsonStringField(s, field string) string {
	key := `"` + field + `":"`
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key):]
	if j := strings.Index(rest, `"`); j >= 0 {
		return rest[:j]
	}
	return ""
}
