//go:build !windows

package setup

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// WindowsPlatform di luar Windows: shortcut/registry tidak ada, jadi
// dilewati dengan catatan. Berguna untuk pengujian di Linux.
type WindowsPlatform struct{}

const (
	MBIconInfo   = 0x40
	MBIconError  = 0x10
	MBIconQuest  = 0x20
	MBYesNo      = 0x04
	MBDefButton2 = 0x100
	IDYes        = 6
)

func MessageBox(title, text string, flags uintptr) int {
	fmt.Printf("[%s] %s\n", title, text)
	return IDYes
}

func (WindowsPlatform) CreateShortcut(linkPath, target, workDir, description string) error {
	return fmt.Errorf("shortcut .lnk hanya di Windows")
}

func (WindowsPlatform) RegisterUninstall(entries []RegEntry) error { return nil }
func (WindowsPlatform) UnregisterUninstall() error                 { return nil }

func (WindowsPlatform) Launch(exePath string) error {
	return fmt.Errorf("menjalankan aplikasi hanya di Windows")
}

func (WindowsPlatform) ScheduleRemoveDir(dir string) error {
	return os.RemoveAll(dir)
}

func OpenBrowser(url string) {
	if os.Getenv("WAHIDHOST_NO_BROWSER") == "1" {
		return
	}
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, url).Start()
}
