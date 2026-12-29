# WahidHost Pro v3.0.3

Generasi baru **Wahid Hosting Domain / Wahid VPS WinHost**: satu file
`WahidHost-Pro.exe` (Go, tanpa Python) yang mengubah PC Windows menjadi
server hosting multi-proyek dengan panel web lokal modern.

## Menjalankan

Dua cara memakai:

- **Installer (disarankan):** klik dua kali `WahidHost-Pro-Setup.exe`,
  pilih shortcut Desktop/Start Menu/autostart login, klik **Install
  Sekarang**. Terinstall per-pengguna di
  `%LOCALAPPDATA%\Programs\WahidHostPro` tanpa hak Administrator,
  terdaftar di Settings → Apps untuk uninstall. Mode senyap untuk
  pemasangan massal: `WahidHost-Pro-Setup.exe /S /autostart`
  (opsi lain: `/nodesktop`, `/nostartmenu`, `/norun`, `/dir="..."`).
- **Portable:** klik dua kali `WahidHost-Pro.exe` langsung.

Panel admin terbuka di browser (`http://127.0.0.1:47831`, hanya dari PC
ini). Gateway proyek berjalan di port 8000 untuk LAN/internet.
Install menimpa versi lama dengan aman; config/proyek/token di
`%APPDATA%\WahidHostPro` tidak hilang, termasuk saat uninstall
(kecuali memilih hapus data secara eksplisit).

## Fitur

- Dashboard modern (sidebar, statistik, pencarian/filter, kartu/daftar,
  gelap/terang, responsif HP), wizard Tambah Proyek 3 langkah.
- Deteksi otomatis: statis, PHP, Laravel, Node/Vite/Next, Go (termasuk
  port hardcoded), Django, Flask, FastAPI, proxy, custom, plus
  **Program Terminal (CLI)** dan **Script Sekali Jalan**. Program yang
  menunggu ketikan terminal (Python `input(...)`, Node `readline`,
  PHP `fgets(STDIN)`, Go `fmt.Scan`) dikenali sejak folder
  ditambahkan, diberi peringatan bahwa ia bukan website dan tidak
  bisa diberi URL LAN/publik/tunnel, tidak dijalankan berulang
  (tombol **Jalankan Sekali** hanya untuk output log, stdin
  tertutup); script sekali jalan berstatus **Selesai (exit 0)**.
  Server web sungguhan tetap menang walau ada `input()` di fungsi
  lain. Proyek tersimpan yang jenisnya keliru (mis. "flask" padahal
  CLI) diperbarui otomatis tanpa menghapus config. Entry Python
  dipindai dari semua file `.py` root + subfolder satu tingkat (tidak
  harus `app.py`; file contoh/test tidak dipilih), venv proyek
  (`.venv`/`venv`/`env`) dipakai interpreter-nya, Windows memakai
  `py -3`/python non-stub Store, Flask lewat flask CLI agar port pasti.
- Preflight sebelum Start + diagnosis Bahasa Indonesia di kartu proyek
  (file utama hilang, modul belum terinstall, Python tidak di PATH,
  port dipakai, sintaks) lengkap dengan log terakhir, tombol
  **Install Dependensi** (pip/npm/composer/go mod, hanya atas klik),
  **Lihat Log**, dan **Salin Log**. Perintah default lama yang salah
  (mis. `python app.py` padahal file-nya `suara_tts.py`) disembuhkan
  otomatis. Quick Tunnel hanya dimulai setelah proyek listening;
  selama belum sehat status publik "menunggu proyek jalan".
- Start/Stop/Restart, Nyalakan/Matikan Semua, health-check, uptime,
  auto-restart crash dengan backoff (maks. 5×), port bentrok dipindah.
- Log per proyek + gateway/tunnel, pencarian, unduh, bersihkan.
- Gateway reverse proxy: routing domain & alias, aset absolut via
  Referer, proyek Default, portal hub, WebSocket, streaming, semua
  metode HTTP, rewrite redirect, statis aman (traversal/symlink
  ditolak, SPA fallback, hanya GET/HEAD).
- URL LAN/gateway/publik + Salin/Buka/QR (QR dibuat offline).
- Cloudflare: deteksi + unduh resmi cloudflared, Quick Tunnel per
  proyek, Named Tunnel token domain tetap (token terenkripsi DPAPI di
  Windows, tidak pernah ditampilkan kembali), cek DNS domain. Semua
  proses anak di Windows (cloudflared, proyek, install dependensi)
  berjalan tanpa jendela konsol terlihat (`CREATE_NO_WINDOW` +
  `HideWindow`); output tetap masuk log aplikasi.
- Pengaturan: port gateway, auto-start, multi-tunnel, tema, backup
  config otomatis (30 snapshot) + pulihkan, impor config WinHost lama
  (`%APPDATA%\WinHost\config.json`, token lama tidak diimpor), tombol
  firewall Windows (netsh, perlu Administrator), autostart login.
- Keamanan: panel admin hanya 127.0.0.1, single-instance dengan
  takeover versi lama, config tulis atomik + backup, gerbang kata
  sandi gateway/portal (hash + sesi 12 jam + rate limit), tanpa PIN
  default, proses/tunnel yang dimatikan hanya milik aplikasi ini.

## Build dari source

Syarat Go 1.23+. Dependensi satu-satunya (QR, `skip2/go-qrcode`, MIT)
sudah di-vendor, jadi bisa rebuild offline:

```bash
./build.sh            # WahidHost-Pro.exe + WahidHost-Pro-Setup.exe + ikon PNG
go test -mod=vendor ./...
go build -mod=vendor -o wahidhost .   # binary OS saat ini
```

`build.sh` berurutan: (1) `go run ./cmd/makeicon` menggambar ikon
prosedural (W putih + globe emas di gradasi navy-teal) menjadi
`assets/icon.ico` multi-ukuran 16–256 + PNG, dan menulis resource
Windows `rsrc_windows_amd64.syso` (ikon + metadata versi) untuk
aplikasi, installer, dan uninstaller — tanpa alat eksternal;
(2) build aplikasi; (3) build uninstaller kecil; (4) tanam keduanya
sebagai payload ke installer. File `cmd/installer/payload-*.exe` di
source hanya placeholder dan ditimpa langkah (4); installer menolak
jalan bila payload-nya masih placeholder. Semua bisa offline
(dependensi QR ter-vendor).

Data aplikasi: `%APPDATA%\WahidHostPro\config.json` (Windows) —
override dengan env `WAHIDHOST_DATA_DIR`. Port panel override dengan
`WAHIDHOST_ADMIN_PORT` / `--port=NNNN`, matikan auto-buka browser
dengan `--no-browser`.

## Batas

Runtime PHP/Node/Python/Go tidak dibundel. Quick Tunnel URL berubah
dan dibatasi Cloudflare. Exe belum ditandatangani (SmartScreen).
Lihat `WahidHost-Pro-Panduan.md` untuk panduan pengguna.
