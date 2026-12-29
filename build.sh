#!/usr/bin/env bash
# Build WahidHost Pro (Windows 64-bit): aplikasi + installer + ikon.
# Syarat: Go terpasang (https://go.dev/dl). Semua dependensi sudah
# di-vendor dan ikon/resource dihasilkan skrip lokal (cmd/makeicon),
# jadi build bisa offline: ./build.sh
set -euo pipefail
cd "$(dirname "$0")"
OUT="${1:-$HOME/workspace/your_files}"
mkdir -p "$OUT"
export CGO_ENABLED=0

# 1) Ikon + resource .syso (ikon exe + metadata versi 3.0.3).
#    Lewati dengan SKIP_ICON=1 untuk memakai file yang sudah ada.
if [ "${SKIP_ICON:-0}" != "1" ]; then
  go run -mod=vendor ./cmd/makeicon .
fi

LDFLAGS="-s -w -H=windowsgui"
build_win() { # paket, keluaran
  GOOS=windows GOARCH=amd64 go build -mod=vendor -trimpath -ldflags "$LDFLAGS" -o "$2" "$1"
}

# 2) Aplikasi (portable, berikon).
build_win . "$OUT/WahidHost-Pro.exe"

# 3) Uninstaller kecil, lalu tanam aplikasi + uninstaller ke installer.
TMPBIN="$(mktemp -d)"
trap 'rm -rf "$TMPBIN"' EXIT
build_win ./cmd/uninstaller "$TMPBIN/Uninstall.exe"
cp "$OUT/WahidHost-Pro.exe" cmd/installer/payload-app.exe
cp "$TMPBIN/Uninstall.exe" cmd/installer/payload-uninstall.exe
build_win ./cmd/installer "$OUT/WahidHost-Pro-Setup.exe"

# 4) Pratinjau ikon.
cp assets/icon.png "$OUT/WahidHost-Pro-Icon.png"

echo "OK:"
ls -lh "$OUT/WahidHost-Pro.exe" "$OUT/WahidHost-Pro-Setup.exe" "$OUT/WahidHost-Pro-Icon.png"
