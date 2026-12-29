// Uninstall.exe — uninstaller WahidHost Pro (terdaftar di Apps & features).
// Tanpa argumen: konfirmasi lewat kotak dialog. /S: senyap.
// Data/config pengguna hanya dihapus bila /purgedata atau dipilih eksplisit.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"wahidhostpro/internal/setup"
)

func main() {
	opts, err := setup.ParseArgs(os.Args[1:])
	if err != nil {
		setup.MessageBox("Uninstall WahidHost Pro", err.Error(), setup.MBIconError)
		os.Exit(2)
	}
	opts.Uninstall = true
	// Bila uninstaller jalan dari folder install custom, pakai folder itu.
	if opts.InstallDir == "" {
		if exe, err := os.Executable(); err == nil {
			dir := filepath.Dir(exe)
			if _, err := os.Stat(filepath.Join(dir, setup.AppExeName)); err == nil {
				opts.InstallDir = dir
			}
		}
	}
	if !opts.Silent {
		answer := setup.MessageBox("Uninstall WahidHost Pro",
			"Hapus WahidHost Pro dari PC ini?\n\n"+
				"Program, shortcut, dan autostart akan dihapus.\n"+
				"Config, daftar proyek, dan token Anda TIDAK ikut dihapus.",
			setup.MBIconQuest|setup.MBYesNo)
		if answer != setup.IDYes {
			return
		}
		if !opts.PurgeData {
			answer = setup.MessageBox("Hapus data juga?",
				"Sekalian hapus data & config Anda di:\n"+opts.DataDir()+"\n\n"+
					"Termasuk daftar proyek dan token Cloudflare. Tidak bisa dibatalkan.\n\n"+
					"Pilih No bila ingin menyimpan data (disarankan).",
				setup.MBIconQuest|setup.MBYesNo|setup.MBDefButton2)
			opts.PurgeData = answer == setup.IDYes
		}
	}
	res, err := setup.Uninstall(opts, setup.WindowsPlatform{})
	if err != nil {
		if !opts.Silent {
			setup.MessageBox("Uninstall WahidHost Pro — Gagal", err.Error(), setup.MBIconError)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if !opts.Silent {
		msg := "WahidHost Pro sudah di-uninstall."
		if opts.PurgeData {
			msg += "\nData & config Anda juga sudah dihapus."
		} else {
			msg += "\nData & config Anda tetap tersimpan di:\n" + opts.DataDir()
		}
		for _, w := range res.Warnings {
			msg += "\n\nCatatan: " + w
		}
		setup.MessageBox("Uninstall WahidHost Pro", msg, setup.MBIconInfo)
	}
}
