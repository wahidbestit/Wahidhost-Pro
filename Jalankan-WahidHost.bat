@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"

rem ============================================================
rem  WahidHost Pro - Test Build & Jalankan (Windows)
rem  Otomatis: cek Go -> test -> build -> jalankan aplikasi.
rem  Argumen diteruskan ke aplikasi, contoh:
rem     Jalankan-WahidHost.bat --no-browser
rem ============================================================

rem --- Lingkungan Go (Go portable, tanpa hak admin) ---
rem     Data aplikasi dan port dipisah dari WinHost v2.2.
set "GOROOT=D:\Go"
set "PATH=D:\Go\bin;%PATH%"
set "GOCACHE=%~dp0.go-cache"
set "GOTMPDIR=%~dp0.go-tmp"
set "GOPATH=%~dp0.go-path"
set "WAHIDHOST_DATA_DIR=%~dp0.wahidhost-pro-data"
set "WAHIDHOST_ADMIN_PORT=47832"

if not exist "%GOROOT%\bin\go.exe" (
    echo [ERROR] Go tidak ditemukan di %GOROOT%\bin\go.exe
    echo         Unduh paket ZIP dari https://go.dev/dl lalu ekstrak ke D:\Go
    goto :akhir
)

echo ============================================================
echo  WahidHost Pro - Build dan Jalankan
echo  Folder : %~dp0
echo  Waktu  : %DATE% %TIME%
echo ============================================================
go version
echo.

echo --- [1/3] Menjalankan test ---
go test -mod=vendor ./...
if errorlevel 1 (
    echo.
    echo [PERINGATAN] Ada test yang gagal, build tetap dilanjutkan.
)
echo.

echo --- [2/3] Build aplikasi ---
if not exist "dist" mkdir "dist"
go build -mod=vendor -trimpath -o "dist\WahidHost-Pro.exe" .
if errorlevel 1 (
    echo.
    echo [ERROR] Build gagal. Lihat pesan Go di atas.
    goto :akhir
)
echo Build OK: dist\WahidHost-Pro.exe
echo.

echo --- [3/3] Menjalankan aplikasi ---
echo.
echo  Panel admin : http://127.0.0.1:47832
echo  Gateway     : port 18001
echo  Data        : %WAHIDHOST_DATA_DIR%
echo  Berhenti    : tekan Ctrl+C atau tutup jendela ini
echo.
"dist\WahidHost-Pro.exe" --port=47832 %*
if errorlevel 1 (
    echo.
    echo [ERROR] Aplikasi berhenti dengan error.
)

:akhir
echo.
pause
