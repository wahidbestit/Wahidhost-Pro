//go:build !windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

// Di luar Windows token dienkripsi AES-GCM dengan kunci file lokal
// (izin 0600 di folder data). Ini fallback jujur — bukan Base64 polos —
// tetapi perlindungan utamanya adalah izin file akun pengguna.
func secretKey() ([]byte, error) {
	dir := dataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, ".secret-key")
	if b, err := os.ReadFile(p); err == nil && len(b) == 32 {
		return b, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func encryptSecret(plain string) (string, error) {
	key, err := secretKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return "AESGCM:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptSecret(stored string) (string, error) {
	if len(stored) < 7 || stored[:7] != "AESGCM:" {
		return "", fmt.Errorf("format token tersimpan tidak dikenali")
	}
	raw, err := base64.StdEncoding.DecodeString(stored[7:])
	if err != nil {
		return "", err
	}
	key, err := secretKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("token tersimpan rusak")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("sh", "-c", command)
	prepareCmd(cmd)
	return cmd
}

// prepareCmd menaruh proses anak di process group sendiri agar
// killTree mematikan seluruh pohonnya.
func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(pid int) {
	// Bunuh process group milik proses yang kita buat sendiri.
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func openBrowser(url string) {
	if os.Getenv("WAHIDHOST_NO_BROWSER") == "1" {
		return
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
		return
	}
	_ = exec.Command("xdg-open", url).Start()
}

func showFatal(title, text string) {
	fmt.Fprintln(os.Stderr, title)
	fmt.Fprintln(os.Stderr, text)
}

func pickProjectFolder() (string, error) {
	return "", fmt.Errorf("dialog pilih folder native hanya tersedia di Windows")
}

func autostartPath() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", "com.wahidhost.pro.plist")
	}
	return filepath.Join(home, ".config", "autostart", "wahidhost-pro.desktop")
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
	var content string
	if runtime.GOOS == "darwin" {
		content = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\"><dict><key>Label</key><string>com.wahidhost.pro</string><key>ProgramArguments</key><array><string>" + exe + "</string></array><key>RunAtLoad</key><true/></dict></plist>\n"
	} else {
		content = "[Desktop Entry]\nType=Application\nName=WahidHost Pro\nExec=" + exe + "\nX-GNOME-Autostart-enabled=true\n"
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func firewallAdd(port int) (string, error) {
	return "", fmt.Errorf("tombol firewall otomatis hanya untuk Windows. Di Linux/macOS buka port %d lewat firewall sistem Anda bila perlu akses LAN", port)
}
