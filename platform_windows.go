//go:build windows

package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"
)

// --- DPAPI untuk token Cloudflare ---
var (
	crypt32                  = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData     = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData   = crypt32.NewProc("CryptUnprotectData")
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procLocalFree            = kernel32.NewProc("LocalFree")
	user32                   = syscall.NewLazyDLL("user32.dll")
	procMessageBox           = user32.NewProc("MessageBoxW")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
	shell32                  = syscall.NewLazyDLL("shell32.dll")
	procSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
	ole32                    = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx       = ole32.NewProc("CoInitializeEx")
	procCoUninitialize       = ole32.NewProc("CoUninitialize")
	procCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
)

type browseInfo struct {
	hwndOwner      uintptr
	pidlRoot       uintptr
	pszDisplayName *uint16
	lpszTitle      *uint16
	ulFlags        uint32
	lpfn           uintptr
	lParam         uintptr
	iImage         int32
}

// pickProjectFolder displays the native Windows folder picker from the
// local admin panel. Lock the goroutine to its OS thread for COM/Shell UI.
func pickProjectFolder() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, 0x2) // COINIT_APARTMENTTHREADED
	if int32(hr) < 0 {
		return "", fmt.Errorf("gagal membuka dialog folder Windows (COM 0x%08X)", uint32(hr))
	}
	defer procCoUninitialize.Call()

	title, err := syscall.UTF16PtrFromString("Pilih folder proyek WahidHost Pro")
	if err != nil {
		return "", err
	}
	var displayName [260]uint16
	info := browseInfo{
		hwndOwner:      func() uintptr { h, _, _ := procGetForegroundWindow.Call(); return h }(),
		pszDisplayName: &displayName[0],
		lpszTitle:      title,
		ulFlags:        0x0001 | 0x0010 | 0x0040, // folders only, edit box, new dialog style
	}
	pidl, _, _ := procSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&info)))
	if pidl == 0 {
		return "", nil // user cancelled
	}
	defer procCoTaskMemFree.Call(pidl)

	path := make([]uint16, 32768)
	ok, _, callErr := procSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&path[0])))
	if ok == 0 {
		return "", fmt.Errorf("gagal membaca folder yang dipilih: %v", callErr)
	}
	return syscall.UTF16ToString(path), nil
}

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func dpapi(data []byte, protect bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("data kosong")
	}
	in := dataBlob{cbData: uint32(len(data)), pbData: &data[0]}
	var out dataBlob
	proc := procCryptUnprotectData
	if protect {
		proc = procCryptProtectData
	}
	// CRYPTPROTECT_UI_FORBIDDEN = 0x1
	r, _, err := proc.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0x1, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, fmt.Errorf("DPAPI gagal: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	res := make([]byte, out.cbData)
	copy(res, unsafe.Slice(out.pbData, out.cbData))
	return res, nil
}

func encryptSecret(plain string) (string, error) {
	enc, err := dpapi([]byte(plain), true)
	if err != nil {
		return "", err
	}
	return "DPAPI:" + base64.StdEncoding.EncodeToString(enc), nil
}

func decryptSecret(stored string) (string, error) {
	if len(stored) < 6 || stored[:6] != "DPAPI:" {
		return "", fmt.Errorf("format token tersimpan tidak dikenali")
	}
	raw, err := base64.StdEncoding.DecodeString(stored[6:])
	if err != nil {
		return "", err
	}
	dec, err := dpapi(raw, false)
	if err != nil {
		return "", err
	}
	return string(dec), nil
}

// --- proses ---
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("cmd", "/C", command)
	prepareCmd(cmd)
	return cmd
}

// prepareCmd menyembunyikan jendela konsol proses anak sepenuhnya:
// HideWindow + CREATE_NO_WINDOW. Berlaku untuk cloudflared
// Quick/Named Tunnel, proses proyek, dan install dependensi —
// output tetap tertangkap pipe ke log, tidak ada jendela hitam
// kosong yang menggantung di layar pengguna.
func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: hiddenWindowCreationFlags(),
	}
}

// hiddenCommand membuat perintah sistem tanpa jendela konsol.
func hiddenCommand(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	prepareCmd(cmd)
	return cmd
}

func killTree(pid int) {
	// Hanya PID milik WahidHost Pro sendiri (bukan kill berdasarkan nama).
	_ = hiddenCommand("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}

func openBrowser(url string) {
	if os.Getenv("WAHIDHOST_NO_BROWSER") == "1" {
		return
	}
	_ = hiddenCommand("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

func showFatal(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

// --- autostart login (folder Startup) ---
func autostartPath() string {
	appData := os.Getenv("APPDATA")
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "WahidHostPro.bat")
}

func autostartEnabled() bool { return fileExists(autostartPath()) }

func setAutostart(on bool) error {
	p := autostartPath()
	if !on {
		err := os.Remove(p)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	content := "@echo off\r\nstart \"\" \"" + exe + "\"\r\n"
	return os.WriteFile(p, []byte(content), 0o644)
}

// --- firewall ---
func firewallAdd(port int) (string, error) {
	name := "WahidHost Pro Gateway " + strconv.Itoa(port)
	// Hapus aturan lama bernama sama dulu (abaikan error), lalu tambah.
	_ = hiddenCommand("netsh", "advfirewall", "firewall", "delete", "rule", "name="+name).Run()
	out, err := hiddenCommand("netsh", "advfirewall", "firewall", "add", "rule",
		"name="+name, "dir=in", "action=allow", "protocol=TCP",
		"localport="+strconv.Itoa(port)).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("gagal menambah aturan firewall (perlu Administrator): %s", string(out))
	}
	return string(out), nil
}
