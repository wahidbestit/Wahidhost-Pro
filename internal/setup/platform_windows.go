//go:build windows

package setup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// WindowsPlatform: implementasi Platform sungguhan di Windows.
type WindowsPlatform struct{}

var (
	user32         = syscall.NewLazyDLL("user32.dll")
	procMessageBox = user32.NewProc("MessageBoxW")
)

const (
	MBIconInfo   = 0x00000040
	MBIconError  = 0x00000010
	MBIconQuest  = 0x00000020
	MBYesNo      = 0x00000004
	MBDefButton2 = 0x00000100
	IDYes        = 6
)

func MessageBox(title, text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
	return int(r)
}

func hiddenCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return cmd
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func (WindowsPlatform) CreateShortcut(linkPath, target, workDir, description string) error {
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return err
	}
	script := fmt.Sprintf(
		"$ws = New-Object -ComObject WScript.Shell; "+
			"$s = $ws.CreateShortcut(%s); "+
			"$s.TargetPath = %s; "+
			"$s.WorkingDirectory = %s; "+
			"$s.Description = %s; "+
			"$s.IconLocation = %s; "+
			"$s.Save()",
		psQuote(linkPath), psQuote(target), psQuote(workDir), psQuote(description), psQuote(target+",0"))
	out, err := hiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (WindowsPlatform) RegisterUninstall(entries []RegEntry) error {
	var firstErr error
	for _, e := range entries {
		typ := "REG_SZ"
		if e.Dword {
			typ = "REG_DWORD"
		}
		if err := hiddenCmd("reg", "add", RegistryKey, "/v", e.Name, "/t", typ, "/d", e.Value, "/f").Run(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (WindowsPlatform) UnregisterUninstall() error {
	// Kunci yang sudah tidak ada bukan kegagalan.
	_ = hiddenCmd("reg", "delete", RegistryKey, "/f").Run()
	return nil
}

func (WindowsPlatform) Launch(exePath string) error {
	cmd := hiddenCmd(exePath)
	cmd.Dir = filepath.Dir(exePath)
	return cmd.Start()
}

func (WindowsPlatform) ScheduleRemoveDir(dir string) error {
	// Uninstaller berjalan dari folder itu, jadi penghapusan ditunda
	// beberapa detik lewat cmd terpisah setelah proses ini keluar.
	script := fmt.Sprintf(`timeout /t 2 /nobreak >nul & rmdir /s /q "%s"`, dir)
	cmd := exec.Command("cmd", "/c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200 | 0x08000000} // CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW
	return cmd.Start()
}

// OpenBrowser membuka URL di browser bawaan Windows.
func OpenBrowser(url string) {
	_ = hiddenCmd("rundll32", "url.dll,FileProtocolHandler", url).Start()
}
