// WahidHost-Pro-Setup.exe — installer WahidHost Pro tanpa hak Administrator.
// Aplikasi + uninstaller tertanam di dalam file ini. Tanpa argumen membuka
// jendela instalasi Bahasa Indonesia di browser lokal; /S untuk senyap.
package main

import (
	"bufio"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"wahidhostpro/internal/setup"
)

//go:embed payload-app.exe
var payloadApp []byte

//go:embed payload-uninstall.exe
var payloadUninstall []byte

//go:embed icon.png
var iconPNG []byte

func payload() (setup.Payload, error) {
	if len(payloadApp) < 1<<20 || payloadApp[0] != 'M' || payloadApp[1] != 'Z' {
		return setup.Payload{}, fmt.Errorf("payload aplikasi di installer ini masih placeholder.\n\n" +
			"Bangun ulang dari source dengan ./build.sh agar exe aplikasi sungguhan tertanam.")
	}
	p := setup.Payload{AppExe: payloadApp}
	if len(payloadUninstall) > 100<<10 && payloadUninstall[0] == 'M' && payloadUninstall[1] == 'Z' {
		p.Uninstaller = payloadUninstall
	}
	return p, nil
}

func logSilent(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
	fmt.Print(line)
	if tmp := os.TempDir(); tmp != "" {
		f, err := os.OpenFile(filepath.Join(tmp, "WahidHostPro-Setup.log"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString(line)
			f.Close()
		}
	}
}

func runSilent(opts setup.Options) error {
	plat := setup.WindowsPlatform{}
	if opts.Uninstall {
		res, err := setup.Uninstall(opts, plat)
		if err != nil {
			logSilent("Uninstall gagal: %v", err)
			return err
		}
		logSilent("WahidHost Pro di-uninstall dari %s (data pengguna %s). Peringatan: %s",
			res.InstallDir, map[bool]string{true: "ikut dihapus", false: "tetap disimpan"}[opts.PurgeData],
			strings.Join(res.Warnings, "; "))
		return nil
	}
	p, err := payload()
	if err != nil {
		logSilent("Install gagal: %v", err)
		return err
	}
	res, err := setup.Install(opts, p, plat)
	if err != nil {
		logSilent("Install gagal: %v", err)
		return err
	}
	logSilent("WahidHost Pro v%s terinstall di %s. Peringatan: %s",
		setup.Version, res.InstallDir, strings.Join(res.Warnings, "; "))
	return nil
}

// ---------- UI web lokal ----------
// Server HTTP sengaja ditulis minimal di atas net mentah (tanpa net/http)
// agar installer tidak membengkak beberapa MB oleh stack TLS.

type uiServer struct {
	opts  setup.Options
	token string
	done  chan struct{}
}

type installRequest struct {
	Desktop    bool   `json:"desktop"`
	StartMenu  bool   `json:"startMenu"`
	Autostart  bool   `json:"autostart"`
	RunAfter   bool   `json:"runAfter"`
	InstallDir string `json:"installDir"`
	PurgeData  bool   `json:"purgeData"`
}

type httpRequest struct {
	method  string
	path    string
	headers map[string]string
	body    []byte
}

func readRequest(conn net.Conn) (*httpRequest, error) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(io.LimitReader(conn, 256<<10))
	line, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return nil, fmt.Errorf("request tidak valid")
	}
	req := &httpRequest{method: parts[0], path: parts[1], headers: map[string]string{}}
	for {
		h, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		h = strings.TrimRight(h, "\r\n")
		if h == "" {
			break
		}
		if i := strings.Index(h, ":"); i > 0 {
			req.headers[strings.ToLower(strings.TrimSpace(h[:i]))] = strings.TrimSpace(h[i+1:])
		}
	}
	if n, err := strconv.Atoi(req.headers["content-length"]); err == nil && n > 0 {
		if n > 64<<10 {
			n = 64 << 10
		}
		req.body = make([]byte, n)
		if _, err := io.ReadFull(reader, req.body); err != nil {
			return nil, err
		}
	}
	if i := strings.Index(req.path, "?"); i >= 0 {
		req.path = req.path[:i]
	}
	return req, nil
}

func respond(conn net.Conn, status int, contentType string, body []byte) {
	reason := map[int]string{200: "OK", 400: "Bad Request", 403: "Forbidden", 404: "Not Found", 500: "Internal Server Error"}[status]
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n",
		status, reason, contentType, len(body))
	_, _ = conn.Write(body)
}

func respondJSON(conn net.Conn, status int, v any) {
	data, _ := json.Marshal(v)
	respond(conn, status, "application/json; charset=utf-8", data)
}

func (s *uiServer) handle(conn net.Conn) {
	defer conn.Close()
	req, err := readRequest(conn)
	if err != nil {
		return
	}
	switch {
	case req.method == "GET" && req.path == "/":
		page := installPage
		if s.opts.Uninstall {
			page = uninstallPage
		}
		page = strings.ReplaceAll(page, "__TOKEN__", s.token)
		page = strings.ReplaceAll(page, "__VERSION__", setup.Version)
		page = strings.ReplaceAll(page, "__DIR__", s.opts.InstallDirResolved())
		page = strings.ReplaceAll(page, "__DATADIR__", s.opts.DataDir())
		autostart := "false"
		if _, err := os.Stat(s.opts.AutostartPath()); err == nil {
			autostart = "true"
		}
		page = strings.ReplaceAll(page, "__AUTOSTART__", autostart)
		respond(conn, 200, "text/html; charset=utf-8", []byte(page))
	case req.method == "GET" && req.path == "/icon.png":
		respond(conn, 200, "image/png", iconPNG)
	case req.method == "POST" && strings.HasPrefix(req.path, "/api/"):
		if req.headers["x-setup-token"] != s.token {
			respondJSON(conn, 403, map[string]any{"error": "token tidak valid"})
			return
		}
		s.handleAPI(conn, req)
	default:
		respond(conn, 404, "text/plain; charset=utf-8", []byte("tidak ditemukan"))
	}
}

func (s *uiServer) handleAPI(conn net.Conn, req *httpRequest) {
	var body installRequest
	_ = json.Unmarshal(req.body, &body)
	switch req.path {
	case "/api/install":
		opts := s.opts
		opts.Desktop, opts.StartMenu = body.Desktop, body.StartMenu
		opts.Autostart, opts.AutostartSet = body.Autostart, true
		opts.RunAfter, opts.RunSet = body.RunAfter, true
		if strings.TrimSpace(body.InstallDir) != "" {
			opts.InstallDir = strings.TrimSpace(body.InstallDir)
		}
		p, err := payload()
		if err != nil {
			respondJSON(conn, 500, map[string]any{"error": err.Error()})
			return
		}
		res, err := setup.Install(opts, p, setup.WindowsPlatform{})
		if err != nil {
			respondJSON(conn, 500, map[string]any{"error": err.Error()})
			return
		}
		respondJSON(conn, 200, map[string]any{"ok": true, "dir": res.InstallDir, "exe": res.ExePath, "warnings": res.Warnings})
	case "/api/uninstall":
		opts := s.opts
		opts.PurgeData = body.PurgeData
		res, err := setup.Uninstall(opts, setup.WindowsPlatform{})
		if err != nil {
			respondJSON(conn, 500, map[string]any{"error": err.Error()})
			return
		}
		respondJSON(conn, 200, map[string]any{"ok": true, "dir": res.InstallDir, "warnings": res.Warnings})
	case "/api/launch":
		exe := filepath.Join(s.opts.InstallDirResolved(), setup.AppExeName)
		if err := (setup.WindowsPlatform{}).Launch(exe); err != nil {
			respondJSON(conn, 500, map[string]any{"error": err.Error()})
			return
		}
		respondJSON(conn, 200, map[string]any{"ok": true})
	case "/api/close":
		respondJSON(conn, 200, map[string]any{"ok": true})
		go func() {
			time.Sleep(200 * time.Millisecond)
			close(s.done)
		}()
	default:
		respondJSON(conn, 404, map[string]any{"error": "tidak ditemukan"})
	}
}

func runUI(opts setup.Options) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	s := &uiServer{opts: opts, token: hex.EncodeToString(raw), done: make(chan struct{})}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(conn)
		}
	}()
	url := fmt.Sprintf("http://127.0.0.1:%d", ln.Addr().(*net.TCPAddr).Port)
	if os.Getenv("WAHIDHOST_NO_BROWSER") != "1" {
		setup.OpenBrowser(url)
	} else {
		fmt.Println("UI installer:", url)
	}
	select {
	case <-s.done:
	case <-time.After(20 * time.Minute): // jangan menggantung selamanya
	}
	_ = ln.Close()
	return nil
}

func main() {
	opts, err := setup.ParseArgs(os.Args[1:])
	if err != nil {
		setup.MessageBox("WahidHost Pro Setup", err.Error(), setup.MBIconError)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if opts.Silent {
		if err := runSilent(opts); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := runUI(opts); err != nil {
		setup.MessageBox("WahidHost Pro Setup — Gagal", err.Error(), setup.MBIconError)
		os.Exit(1)
	}
}

const pageStyle = `<style>
*{box-sizing:border-box}body{margin:0;font-family:system-ui,"Segoe UI",Roboto,sans-serif;background:#0b1220;color:#e6eefc;
display:flex;align-items:center;justify-content:center;min-height:100vh;padding:18px}
.card{background:#111c30;border:1px solid #24365a;border-radius:18px;max-width:560px;width:100%;padding:28px;box-shadow:0 18px 50px rgba(0,0,0,.45)}
.head{display:flex;gap:16px;align-items:center;margin-bottom:6px}.head img{width:64px;height:64px;border-radius:15px}
h1{font-size:24px;margin:0}.sub{color:#93a7c4;margin:4px 0 0}
label.opt{display:flex;gap:12px;align-items:flex-start;background:#16233c;border:1px solid #24365a;border-radius:12px;
padding:13px 15px;margin:10px 0;cursor:pointer}label.opt input{width:19px;height:19px;margin-top:2px;accent-color:#0ea5e9}
label.opt b{display:block}label.opt span{color:#93a7c4;font-size:13px}
.field{margin:14px 0}.field label{font-size:13px;color:#93a7c4;display:block;margin-bottom:6px}
.field input{width:100%;padding:11px 13px;border-radius:10px;border:1px solid #24365a;background:#0b1220;color:#e6eefc;font:inherit}
.note{color:#93a7c4;font-size:13px;line-height:1.55;background:#0d1830;border:1px solid #1d2f52;border-radius:12px;padding:12px 15px;margin:14px 0}
.btn{display:block;width:100%;padding:15px;border:0;border-radius:12px;background:linear-gradient(135deg,#0284c7,#0e7c86);
color:#fff;font-size:17px;font-weight:700;cursor:pointer;margin-top:16px}.btn:disabled{opacity:.55;cursor:wait}
.btn.ghost{background:#16233c;border:1px solid #24365a;color:#e6eefc}
.btn.danger{background:linear-gradient(135deg,#dc2626,#991b1b)}
#result{display:none;margin-top:16px;border-radius:12px;padding:14px 16px;line-height:1.55;white-space:pre-wrap}
#result.ok{display:block;background:#052e1b;border:1px solid #166534}
#result.err{display:block;background:#3b0a0a;border:1px solid #991b1b}
.spin{display:inline-block;width:16px;height:16px;border:3px solid rgba(255,255,255,.35);border-top-color:#fff;
border-radius:50%;animation:s .7s linear infinite;vertical-align:-3px;margin-right:8px}@keyframes s{to{transform:rotate(360deg)}}
</style>`

const pageScript = `<script>
const TOKEN="__TOKEN__";
async function post(path,body){const r=await fetch(path,{method:"POST",headers:{"Content-Type":"application/json","X-Setup-Token":TOKEN},body:JSON.stringify(body||{})});
const d=await r.json().catch(()=>({}));if(!r.ok)throw new Error(d.error||("HTTP "+r.status));return d}
function show(ok,text){const el=document.getElementById("result");el.className=ok?"ok":"err";el.textContent=text}
async function closeSetup(){try{await post("/api/close")}catch(e){}document.body.innerHTML="<div class=card><h1>Selesai</h1><p class=sub>Tab ini boleh ditutup.</p></div>"}
</script>`

const installPage = `<!doctype html><html lang="id"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>WahidHost Pro Setup v__VERSION__</title><link rel="icon" href="/icon.png">` + pageStyle + `</head><body>
<div class="card">
 <div class="head"><img src="/icon.png" alt="Ikon WahidHost Pro">
 <div><h1>Install WahidHost Pro</h1><p class="sub">Versi __VERSION__ · hosting multi-proyek dari PC Windows</p></div></div>
 <div class="field"><label>Lokasi install (per pengguna, tanpa hak Administrator)</label>
 <input id="dir" value="__DIR__"></div>
 <label class="opt"><input type="checkbox" id="desktop" checked><div><b>Shortcut di Desktop</b><span>Ikon WahidHost Pro di layar utama Windows</span></div></label>
 <label class="opt"><input type="checkbox" id="startmenu" checked><div><b>Shortcut di Start Menu</b><span>Muncul saat mencari aplikasi di Start Menu</span></div></label>
 <label class="opt"><input type="checkbox" id="autostart"><div><b>Jalankan otomatis saat login Windows</b><span>Cocok untuk PC server yang selalu menyala</span></div></label>
 <label class="opt"><input type="checkbox" id="run" checked><div><b>Jalankan WahidHost Pro setelah instalasi</b><span>Panel hosting langsung terbuka di browser</span></div></label>
 <div class="note">Install menimpa versi lama dengan aman — versi yang sedang jalan diminta berhenti dulu,
 dan <b>config, daftar proyek, serta token Anda tidak hilang</b> (tersimpan terpisah di __DATADIR__).
 Uninstall nanti tersedia di <b>Settings → Apps</b> Windows.<br><br>
 Catatan: file ini belum ditandatangani sertifikat code-signing, jadi SmartScreen mungkin menampilkan
 peringatan saat pertama dijalankan — pilih <b>More info → Run anyway</b>.</div>
 <button class="btn" id="go" onclick="doInstall()">Install Sekarang</button>
 <div id="result"></div>
 <button class="btn ghost" id="closeBtn" style="display:none" onclick="closeSetup()">Selesai — Tutup</button>
</div>` + pageScript + `<script>
document.getElementById("autostart").checked = __AUTOSTART__;
async function doInstall(){const b=document.getElementById("go");b.disabled=true;b.innerHTML="<span class=spin></span>Menginstall…";
try{const d=await post("/api/install",{desktop:desktop.checked,startMenu:startmenu.checked,autostart:autostart.checked,
runAfter:run.checked,installDir:document.getElementById("dir").value});
let msg="✅ WahidHost Pro v__VERSION__ berhasil diinstall di:\n"+d.dir;
if(d.warnings&&d.warnings.length)msg+="\n\nCatatan:\n- "+d.warnings.join("\n- ");
show(true,msg);b.style.display="none";document.getElementById("closeBtn").style.display="block";
}catch(e){show(false,"❌ Install gagal.\n\n"+e.message);b.disabled=false;b.textContent="Coba Install Lagi"}}
</script></body></html>`

const uninstallPage = `<!doctype html><html lang="id"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Uninstall WahidHost Pro</title><link rel="icon" href="/icon.png">` + pageStyle + `</head><body>
<div class="card">
 <div class="head"><img src="/icon.png" alt="Ikon WahidHost Pro">
 <div><h1>Uninstall WahidHost Pro</h1><p class="sub">Menghapus program dari __DIR__</p></div></div>
 <div class="note">Yang dihapus: program, shortcut Desktop &amp; Start Menu, autostart login, dan entri
 di Settings → Apps.<br><br><b>Config, daftar proyek, dan token Anda TIDAK ikut dihapus</b>
 (tetap di __DATADIR__), jadi install lagi nanti data Anda kembali seperti semula — kecuali Anda
 mencentang pilihan di bawah.</div>
 <label class="opt"><input type="checkbox" id="purge"><div><b>Sekalian hapus data &amp; config saya</b>
 <span>Menghapus __DATADIR__ permanen, termasuk token Cloudflare. Tidak bisa dibatalkan.</span></div></label>
 <button class="btn danger" id="go" onclick="doUninstall()">Uninstall Sekarang</button>
 <div id="result"></div>
 <button class="btn ghost" id="closeBtn" style="display:none" onclick="closeSetup()">Selesai — Tutup</button>
</div>` + pageScript + `<script>
async function doUninstall(){const b=document.getElementById("go");b.disabled=true;b.innerHTML="<span class=spin></span>Menghapus…";
try{const d=await post("/api/uninstall",{purgeData:purge.checked});
let msg="✅ WahidHost Pro sudah di-uninstall.";
if(d.warnings&&d.warnings.length)msg+="\n\nCatatan:\n- "+d.warnings.join("\n- ");
show(true,msg);b.style.display="none";document.getElementById("closeBtn").style.display="block";
}catch(e){show(false,"❌ Uninstall gagal.\n\n"+e.message);b.disabled=false;b.textContent="Coba Lagi"}}
</script></body></html>`
